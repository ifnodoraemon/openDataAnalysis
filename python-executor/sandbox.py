"""
Sandbox security filters for Python code execution.

Defense-in-depth layers:
1. AST pre-check — statically reject dangerous syntax before execution.
2. Import whitelist — only allow pre-declared safe modules.
3. Builtins filtering — remove eval/exec/compile/__import__/type/getattr etc.
4. Restricted open — file access confined to the request working directory.
   Caveat: readers invoked with a path (pandas/pyarrow parquet, for example)
   do their IO inside the library at C level, so they bypass the sandboxed
   open(); for those paths the container boundary is the enforcement point.
5. Deserialization guard — block pickle-based loaders and allow_pickle kwargs.
6. Error sanitization — strip internal paths from tracebacks shown to users.

This filtering is one layer, not the boundary: the executor container also
runs without capabilities, read-only, with rlimits, on an isolated network,
and without control-plane secrets.
"""

import ast
import os
import re
import string
from pathlib import Path

ALLOWED_IMPORTS = frozenset({
    # pyarrow is the parquet engine for pandas: pandas.read_parquet and
    # DataFrame.to_parquet fail without it. Submodules such as
    # pyarrow.parquet are covered by the root package.
    "pandas", "numpy", "pyarrow", "matplotlib", "scipy", "sklearn",
    "json", "csv", "math", "statistics", "re",
    "datetime", "collections", "numbers", "decimal", "fractions",
    "itertools", "functools", "copy", "enum", "string", "textwrap",
    "hashlib", "base64", "random", "warnings", "contextlib",
    "openpyxl",
})

BLOCKED_DUNDER_ATTRS = frozenset({
    "__class__", "__bases__", "__base__", "__subclasses__",
    "__globals__", "__builtins__", "__import__",
    "__code__", "__module__", "__mro__",
    "__dict__", "__getattribute__", "__getattr__",
    "__setattr__", "__delattr__",
    "__loader__", "__spec__", "__path__",
    "__reduce__", "__reduce_ex__",
})

BLOCKED_BUILTINS = frozenset({
    "eval", "exec", "compile", "__import__", "breakpoint",
    "globals", "locals", "vars",
    "exit", "quit", "help", "input",
    "license", "copyright", "credits",
    "type",
    "getattr", "setattr", "delattr",
    "memoryview", "bytearray",
})

BLOCKED_CALL_NAMES = BLOCKED_BUILTINS

BLOCKED_ATTR_NAMES = frozenset({
    "os", "sys", "subprocess", "socket", "importlib", "ctypes",
    "platform", "shutil", "resource", "builtins", "pathlib", "glob",
    "tempfile", "pickle", "marshal", "code", "opcode", "gc", "weakref",
    "traceback", "atexit", "threading", "multiprocessing", "concurrent",
    "asyncio", "runpy", "pkgutil", "site", "sysconfig", "venv",
    "ensurepip", "distutils", "setuptools", "pip",
    "io", "urllib", "http", "xml", "operator",
    "open", "input", "help", "memoryview", "bytearray",
    "exec", "__import__", "globals", "locals", "vars",
    "getattr", "setattr", "delattr", "breakpoint",
    # Pickle-based (de)serialization loaders execute arbitrary code with a
    # crafted payload; block them in allowed libraries (pandas etc.) too.
    "read_pickle", "to_pickle", "read_msgpack", "read_sas", "read_spss",
    "read_stata", "load_module", "find_module", "spec_from_file_location",
    "exec_module", "source_from_cache", "dill", "cloudpickle", "joblib",
})

BLOCKED_ATTRIBUTE_NAMES = BLOCKED_DUNDER_ATTRS | BLOCKED_ATTR_NAMES

# Keyword arguments that enable code-executing deserialization paths.
BLOCKED_KEYWORD_ARGUMENTS = frozenset({
    "allow_pickle",
})

# Calls whose deserialization/loader options accept dangerous kwargs like allow_pickle.
UNPACKING_BLOCKED_CALL_NAMES = frozenset({
    "load",
    "read_array",
    "fromfile",
    "loadtxt",
    "genfromtxt",
    "recfromcsv",
    "recfromtxt",
    "fromregex",
    "read_parquet",
    "read_feather",
    "read_hdf",
    "read_orc",
})


class SecurityViolation(Exception):
    """Raised when user code violates sandbox rules."""
    pass


def _resolve_static_str(node: ast.AST, string_constants: dict[str, str]) -> str | None:
    """Resolve constant string literals, tracked string vars, and literal concatenations."""
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return node.value
    if isinstance(node, ast.Name) and node.id in string_constants:
        return string_constants[node.id]
    if isinstance(node, ast.BinOp) and isinstance(node.op, ast.Add):
        left = _resolve_static_str(node.left, string_constants)
        right = _resolve_static_str(node.right, string_constants)
        if left is not None and right is not None:
            return left + right
    return None


def _validate_format_string(fmt: str) -> None:
    """Reject attribute access or blocked subscript keys inside str.format templates."""
    try:
        parsed = list(string.Formatter().parse(fmt))
    except ValueError:
        return
    for _, field_name, format_spec, _ in parsed:
        if field_name is not None:
            if "." in field_name:
                raise SecurityViolation(
                    "attribute access in format string is not allowed"
                )
            for key in re.findall(r"\[([^\]]+)\]", field_name):
                clean_key = key.strip().strip("'\"")
                if clean_key in BLOCKED_ATTRIBUTE_NAMES or clean_key.startswith("__"):
                    raise SecurityViolation(
                        f"access to '{clean_key}' in format string is not allowed"
                    )
        if format_spec and "{" in format_spec:
            _validate_format_string(format_spec)


def _collect_bindings(
    tree: ast.AST,
) -> tuple[dict[str, str], set[str], set[str]]:
    """Collect static string bindings, dynamic names, and aliases of loader functions."""
    string_constants: dict[str, str] = {}
    non_constant_names: set[str] = set()
    sensitive_call_aliases: set[str] = set()

    def _record_dynamic(name: str) -> None:
        string_constants.pop(name, None)
        non_constant_names.add(name)

    def _mark_target(target: ast.AST, value: ast.AST | None = None) -> None:
        if isinstance(target, ast.Name):
            if value is not None:
                resolved = _resolve_static_str(value, string_constants)
                if resolved is not None and target.id not in non_constant_names:
                    string_constants[target.id] = resolved
                else:
                    _record_dynamic(target.id)
                if (
                    isinstance(value, ast.Attribute)
                    and value.attr in UNPACKING_BLOCKED_CALL_NAMES
                ) or (
                    isinstance(value, ast.Name)
                    and value.id in sensitive_call_aliases
                ):
                    sensitive_call_aliases.add(target.id)
            else:
                _record_dynamic(target.id)
        elif isinstance(target, (ast.Tuple, ast.List)):
            for elt in target.elts:
                _mark_target(elt, None)
        elif isinstance(target, ast.Starred):
            _mark_target(target.value, None)

    for node in ast.walk(tree):
        if isinstance(node, ast.ImportFrom):
            for alias in node.names:
                if alias.name in UNPACKING_BLOCKED_CALL_NAMES:
                    sensitive_call_aliases.add(alias.asname or alias.name)
        elif isinstance(node, ast.Assign):
            for target in node.targets:
                _mark_target(target, node.value)
        elif isinstance(node, ast.AnnAssign):
            _mark_target(node.target, node.value)
        elif isinstance(node, ast.AugAssign):
            _mark_target(node.target, None)
        elif isinstance(node, ast.For):
            _mark_target(node.target, None)
        elif isinstance(node, ast.With):
            for item in node.items:
                if item.optional_vars is not None:
                    _mark_target(item.optional_vars, None)

    return string_constants, non_constant_names, sensitive_call_aliases


def check_code(code: str) -> None:
    """AST pre-check: reject dangerous syntax before execution."""
    try:
        tree = ast.parse(code)
    except SyntaxError as e:
        raise SecurityViolation(f"Syntax error: {e.msg} (line {e.lineno})")

    string_constants, non_constant_names, sensitive_call_aliases = _collect_bindings(tree)

    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            for alias in node.names:
                root = alias.name.split(".")[0]
                if root not in ALLOWED_IMPORTS:
                    raise SecurityViolation(
                        f"import of '{alias.name}' is not allowed"
                    )
                for part in alias.name.split("."):
                    if part in BLOCKED_ATTR_NAMES:
                        raise SecurityViolation(
                            f"import of '{alias.name}' is not allowed"
                        )

        elif isinstance(node, ast.ImportFrom):
            module = node.module or ""
            root = module.split(".")[0]
            if root not in ALLOWED_IMPORTS:
                raise SecurityViolation(
                    f"import from '{module}' is not allowed"
                )
            for part in module.split("."):
                if part in BLOCKED_ATTR_NAMES:
                    raise SecurityViolation(
                        f"import from '{module}' is not allowed"
                    )
            for alias in node.names:
                if alias.name in BLOCKED_ATTR_NAMES:
                    raise SecurityViolation(
                        f"import from '{module}' is not allowed"
                    )

        elif isinstance(node, ast.Attribute):
            if node.attr in BLOCKED_ATTRIBUTE_NAMES:
                raise SecurityViolation(
                    f"access to '{node.attr}' is not allowed"
                )
            if node.attr in {"format", "format_map", "vformat"}:
                if isinstance(node.value, (ast.Constant, ast.BinOp, ast.JoinedStr)):
                    resolved = _resolve_static_str(node.value, string_constants)
                    if resolved is None:
                        raise SecurityViolation("dynamic format string is not allowed")
                    _validate_format_string(resolved)
                elif isinstance(node.value, ast.Name) and node.value.id in string_constants:
                    _validate_format_string(string_constants[node.value.id])

        elif isinstance(node, ast.Call):
            func = node.func
            if isinstance(func, ast.Name) and func.id in BLOCKED_CALL_NAMES:
                raise SecurityViolation(
                    f"call to '{func.id}' is not allowed"
                )
            for keyword in node.keywords:
                if keyword.arg is not None:
                    if keyword.arg in BLOCKED_KEYWORD_ARGUMENTS:
                        raise SecurityViolation(
                            f"keyword argument '{keyword.arg}' is not allowed"
                        )
                else:
                    if isinstance(keyword.value, ast.Dict):
                        for key in keyword.value.keys:
                            if not (
                                isinstance(key, ast.Constant)
                                and isinstance(key.value, str)
                            ):
                                raise SecurityViolation(
                                    "dynamic dictionary unpacking keys are not allowed"
                                )
                            if key.value in BLOCKED_KEYWORD_ARGUMENTS:
                                raise SecurityViolation(
                                    f"keyword argument '{key.value}' is not allowed"
                                )
                    else:
                        target_name = None
                        if isinstance(func, ast.Name) and (
                            func.id in UNPACKING_BLOCKED_CALL_NAMES
                            or func.id in sensitive_call_aliases
                        ):
                            target_name = func.id
                        elif (
                            isinstance(func, ast.Attribute)
                            and func.attr in UNPACKING_BLOCKED_CALL_NAMES
                        ):
                            target_name = func.attr
                        if target_name is not None:
                            raise SecurityViolation(
                                f"dynamic keyword unpacking '**' is not allowed in calls to '{target_name}'"
                            )

            if isinstance(func, ast.Attribute) and func.attr in {
                "format",
                "format_map",
                "vformat",
            }:
                if isinstance(func.value, ast.Name) and func.value.id == "str":
                    if node.args:
                        resolved = _resolve_static_str(node.args[0], string_constants)
                        if resolved is None:
                            raise SecurityViolation(
                                "dynamic format string is not allowed"
                            )
                        _validate_format_string(resolved)
                elif isinstance(func.value, ast.Name):
                    if func.value.id in non_constant_names:
                        if node.args and func.attr in {"format", "vformat"}:
                            resolved_arg = _resolve_static_str(
                                node.args[0], string_constants
                            )
                            if resolved_arg is not None:
                                _validate_format_string(resolved_arg)
                            else:
                                raise SecurityViolation(
                                    "dynamic format string is not allowed"
                                )
                        else:
                            raise SecurityViolation(
                                "dynamic format string is not allowed"
                            )
                elif isinstance(func.value, ast.Call):
                    if node.args and func.attr in {"format", "vformat"}:
                        resolved_arg = _resolve_static_str(
                            node.args[0], string_constants
                        )
                        if resolved_arg is not None:
                            _validate_format_string(resolved_arg)
                        else:
                            raise SecurityViolation(
                                "dynamic format string is not allowed"
                            )
                    else:
                        raise SecurityViolation("dynamic format string is not allowed")
                elif node.args and func.attr in {"format", "vformat"}:
                    resolved_arg = _resolve_static_str(node.args[0], string_constants)
                    if resolved_arg is not None:
                        _validate_format_string(resolved_arg)

        elif isinstance(node, ast.Name):
            if (
                node.id in BLOCKED_BUILTINS
                and isinstance(node.ctx, ast.Load)
            ):
                raise SecurityViolation(
                    f"use of '{node.id}' is not allowed"
                )


def make_restricted_open(work_dir: Path):
    """Return an open() that confines file access to work_dir."""
    real_open = open
    resolved_work_dir = work_dir.resolve()

    def restricted_open(
        file,
        mode="r",
        buffering=-1,
        encoding=None,
        errors=None,
        newline=None,
        closefd=True,
        opener=None,
    ):
        if isinstance(file, int):
            raise PermissionError(
                "opening raw file descriptors is not allowed"
            )
        if not isinstance(file, (str, bytes, os.PathLike)):
            raise PermissionError(
                f"unsupported file argument type: {type(file).__name__}"
            )
        path_input = os.fspath(file)
        if isinstance(path_input, bytes):
            path_input = os.fsdecode(path_input)
        path = Path(path_input)
        if not path.is_absolute():
            path = resolved_work_dir / path
        resolved = path.resolve()
        if not resolved.is_relative_to(resolved_work_dir):
            raise PermissionError(
                f"access to path outside workspace is not allowed: {file}"
            )
        return real_open(
            resolved,
            mode=mode,
            buffering=buffering,
            encoding=encoding,
            errors=errors,
            newline=newline,
            closefd=closefd,
            opener=opener,
        )

    return restricted_open


def create_sandboxed_builtins(work_dir: Path) -> dict:
    """Create a filtered builtins dict with dangerous functions removed."""
    import builtins
    safe = dict(builtins.__dict__)
    for name in BLOCKED_BUILTINS:
        safe.pop(name, None)
    safe["open"] = make_restricted_open(work_dir)
    real_import = builtins.__import__

    def restricted_import(name, globals=None, locals=None, fromlist=(), level=0):
        if level:
            package = (globals or {}).get("__package__", "")
            root = package.split(".")[0]
        else:
            root = str(name).split(".")[0]
        if root not in ALLOWED_IMPORTS:
            raise ImportError(f"import of '{name}' is not allowed")
        return real_import(name, globals, locals, fromlist, level)

    safe["__import__"] = restricted_import
    return safe


def sanitize_error(error: str) -> str:
    """Strip internal file paths from error messages."""
    error = re.sub(r'File "/[^"]*"', 'File "<internal>"', error)
    return error

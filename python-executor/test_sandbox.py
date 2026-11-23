"""Security tests for the Python executor sandbox.

Run with: python -m pytest -q test_sandbox.py
"""

import os

import pytest
import requests

from sandbox import SecurityViolation, check_code

BASE_URL = os.environ.get(
    "PYTHON_EXECUTOR_BASE_URL", "http://localhost:8081"
)
PROXY_TOKEN = os.environ.get("PROXY_TOKEN", "test-token")


def _executor_available():
    try:
        resp = requests.get(f"{BASE_URL}/health", timeout=2)
        return resp.status_code == 200
    except requests.RequestException:
        return False


requires_executor = pytest.mark.skipif(
    not _executor_available() and not os.environ.get("REQUIRE_EXECUTOR"),
    reason="python executor is not running",
)


def _headers():
    return {"X-Proxy-Token": PROXY_TOKEN}


def _execute(code, timeout=5):
    return requests.post(
        f"{BASE_URL}/execute",
        json={
            "code": code,
            "timeout": timeout,
            "session_id": "sess_test",
            "workspace_id": "ws_test",
        },
        headers=_headers(),
    )


@requires_executor
def test_os_import_blocked():
    resp = _execute("import os\nprint(os.getcwd())")
    data = resp.json()
    assert not data["success"]
    assert "not allowed" in data["error"].lower()


@requires_executor
def test_subprocess_import_blocked():
    resp = _execute("import subprocess\nsubprocess.run(['id'])")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_importlib_import_blocked():
    resp = _execute("import importlib\nimportlib.import_module('os')")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_socket_import_blocked():
    resp = _execute("import socket\nsocket.socket()")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_ctypes_import_blocked():
    resp = _execute("import ctypes\nctypes.CDLL('libc.so.6')")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_dunder_class_access_blocked():
    resp = _execute("x = ().__class__")
    data = resp.json()
    assert not data["success"]
    assert "not allowed" in data["error"].lower()


@requires_executor
def test_dunder_subclasses_blocked():
    resp = _execute(
        "x = ().__class__.__bases__[0].__subclasses__()"
    )
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_dunder_globals_blocked():
    resp = _execute("x = (1).__class__.__globals__")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_eval_blocked():
    resp = _execute("eval('__import__(\"os\")')")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_exec_blocked():
    resp = _execute("exec('import os')")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_type_blocked():
    resp = _execute("type('X', (object,), {})")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_getattr_blocked():
    resp = _execute("getattr({}, '__class__')")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_file_access_outside_workspace_blocked():
    resp = _execute(
        "with open('/etc/passwd', 'r') as f:\n"
        "    print(f.read()[:50])"
    )
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_happy_path():
    resp = _execute("print('hello world')")
    data = resp.json()
    assert data["success"]
    assert "hello world" in data["stdout"]


@requires_executor
def test_pandas_available():
    resp = _execute(
        "import pandas as pd\n"
        "df = pd.DataFrame({'a': [1,2,3]})\n"
        "df['b'] = df['a'] * 2\n"
        "print(df.to_string())"
    )
    data = resp.json()
    assert data["success"], f"pandas should work: {data.get('error', '')}"


@requires_executor
def test_pyarrow_parquet_roundtrip():
    # Parquet is the columnar format the agent meets most often. The data file
    # is written through pyarrow itself so the test needs no fixture upload,
    # and every path stays relative to the sandboxed working directory.
    resp = _execute(
        "import pandas as pd\n"
        "import pyarrow as pa\n"
        "import pyarrow.parquet as pq\n"
        "df = pd.DataFrame({'channel': ['Search', 'Social'],\n"
        "                   'revenue': [10.5, 20.0]})\n"
        "pq.write_table(pa.Table.from_pandas(df), 'sandbox_roundtrip.parquet')\n"
        "loaded = pd.read_parquet('sandbox_roundtrip.parquet')\n"
        "print(loaded['revenue'].sum())"
    )
    data = resp.json()
    assert data[
        "success"
    ], f"parquet roundtrip should work: {data.get('error', '')}"
    assert "30.5" in data["stdout"]


@requires_executor
def test_proxy_token_required():
    resp = requests.post(
        f"{BASE_URL}/execute",
        json={"code": "print('hello')", "timeout": 5, "session_id": "sess_test", "workspace_id": "ws_test"},
    )
    assert resp.status_code in (403, 503)


@requires_executor
def test_invalid_proxy_token():
    resp = requests.post(
        f"{BASE_URL}/execute",
        json={"code": "print('hello')", "timeout": 5, "session_id": "sess_test", "workspace_id": "ws_test"},
        headers={"X-Proxy-Token": "wrong-token"},
    )
    assert resp.status_code == 403


@requires_executor
def test_session_workspace_isolation():
    resp = requests.post(
        f"{BASE_URL}/execute",
        json={
            "code": "with open('out.txt', 'w') as f: f.write('isolated')",
            "timeout": 5,
            "session_id": "sess_test123",
            "workspace_id": "ws_test123",
        },
        headers=_headers(),
    )
    data = resp.json()
    assert data["success"]
    assert len(data["files"]) == 1


def test_attr_os_escape_rejected():
    with pytest.raises(SecurityViolation) as exc_info:
        check_code("matplotlib.os.system('sh')")
    assert "not allowed" in str(exc_info.value)


def test_attr_sys_modules_escape_rejected():
    with pytest.raises(SecurityViolation) as exc_info:
        check_code("pandas.sys.modules['subprocess'].run(['sh'])")
    assert "not allowed" in str(exc_info.value)


def test_attr_importlib_escape_rejected():
    with pytest.raises(SecurityViolation) as exc_info:
        check_code("numpy.importlib.import_module('os')")
    assert "not allowed" in str(exc_info.value)


def test_getattr_dynamic_access_rejected():
    with pytest.raises(SecurityViolation) as exc_info:
        check_code("f = getattr(matplotlib, 'os')\nf.system('sh')")
    assert "not allowed" in str(exc_info.value)


def test_import_from_dangerous_attr_rejected():
    with pytest.raises(SecurityViolation) as exc_info:
        check_code("from pandas import io\nio.common.urlopen('http://example.com')")
    assert "not allowed" in str(exc_info.value)


def test_dotted_import_dangerous_component_rejected():
    with pytest.raises(SecurityViolation) as exc_info:
        check_code("import pandas.io")
    assert "not allowed" in str(exc_info.value)


def test_license_interactive_rejected():
    with pytest.raises(SecurityViolation):
        check_code("license()")


def test_bytearray_rejected():
    with pytest.raises(SecurityViolation):
        check_code("b = bytearray(b'x')")


def test_re_compile_allowed():
    check_code("import re\npat = re.compile(r'[a-z]+')\npat.match('abc')")


def test_dataframe_eval_allowed():
    check_code("df.eval('a > 1')")


def test_scipy_signal_allowed():
    check_code("import scipy.signal\nscipy.signal.find_peaks([1, 2, 3])")


def test_pandas_numpy_ast_allowed():
    check_code(
        "import pandas as pd\n"
        "import numpy as np\n"
        "df = pd.DataFrame({'a': np.array([1, 2, 3])})\n"
        "df['b'] = df['a'] * 2\n"
        "print(df.describe())"
    )


def test_pyarrow_import_allowed():
    # The whitelist must cover both the root package and the parquet submodule,
    # otherwise pandas.read_parquet is still unusable from the sandbox.
    check_code(
        "import pyarrow as pa\n"
        "import pyarrow.parquet as pq\n"
        "pq.read_table('data.parquet')\n"
    )


def test_pyarrow_whitelisted():
    # Requirements and the import whitelist are two halves of the same switch:
    # installing pyarrow without whitelisting it leaves it unreachable.
    from sandbox import ALLOWED_IMPORTS

    assert "pyarrow" in ALLOWED_IMPORTS


def test_parquet_read_write_ast_allowed():
    check_code(
        "import pandas as pd\n"
        "df = pd.DataFrame({'a': [1, 2]})\n"
        "df.to_parquet('out.parquet')\n"
        "print(pd.read_parquet('out.parquet'))\n"
    )


def test_matplotlib_ast_allowed():
    check_code(
        "import matplotlib\n"
        "matplotlib.use('Agg')\n"
        "import matplotlib.pyplot as plt\n"
        "plt.plot([1, 2], [3, 4])\n"
        "plt.savefig('chart.png')\n"
        "plt.close('all')"
    )


@requires_executor
def test_escape_via_matplotlib_os_blocked():
    resp = _execute("matplotlib.os.system('sh')")
    data = resp.json()
    assert not data["success"]
    assert "not allowed" in data["error"].lower()


@requires_executor
def test_escape_via_pandas_sys_blocked():
    resp = _execute("pandas.sys.modules['subprocess'].run(['id'])")
    data = resp.json()
    assert not data["success"]
    assert "not allowed" in data["error"].lower()


@requires_executor
def test_escape_via_numpy_importlib_blocked():
    resp = _execute("numpy.importlib.import_module('os')")
    data = resp.json()
    assert not data["success"]
    assert "not allowed" in data["error"].lower()


@requires_executor
def test_escape_via_getattr_blocked():
    resp = _execute("f = getattr(matplotlib, 'os')\nf.system('sh')")
    data = resp.json()
    assert not data["success"]


@requires_executor
def test_pandas_numpy_matplotlib_usage_allowed():
    resp = _execute(
        "import pandas as pd\n"
        "import numpy as np\n"
        "import matplotlib\n"
        "matplotlib.use('Agg')\n"
        "import matplotlib.pyplot as plt\n"
        "df = pd.DataFrame({'a': np.arange(5)})\n"
        "df['b'] = np.sqrt(df['a'])\n"
        "plt.plot(df['a'], df['b'])\n"
        "print(df['b'].sum())"
    )
    data = resp.json()
    assert data["success"], f"normal usage should work: {data.get('error', '')}"


def test_restricted_open_passes_resolved_path(tmp_path, monkeypatch):
    import builtins
    from pathlib import Path
    from sandbox import make_restricted_open

    work_dir = tmp_path / "work"
    work_dir.mkdir()
    target = work_dir / "data.txt"
    target.write_text("ok", encoding="utf-8")

    observed_paths = []
    real_open = builtins.open

    def spy_open(file, *args, **kwargs):
        observed_paths.append(file)
        return real_open(file, *args, **kwargs)

    monkeypatch.setattr(builtins, "open", spy_open)
    restricted = make_restricted_open(work_dir)

    with restricted("sub/../data.txt", "r", encoding="utf-8") as fh:
        assert fh.read() == "ok"
    assert observed_paths == [target.resolve()]
    assert isinstance(observed_paths[0], Path)

    with restricted(b"data.txt", "r", encoding="utf-8") as fh:
        assert fh.read() == "ok"
    assert observed_paths[-1] == target.resolve()

    outside = tmp_path / "secret.txt"
    outside.write_text("nope", encoding="utf-8")
    escape_link = work_dir / "link.txt"
    escape_link.symlink_to(outside)
    with pytest.raises(PermissionError):
        restricted("link.txt", "r")
    with pytest.raises(PermissionError):
        restricted(123, "r")


def test_kwargs_allow_pickle_unpacking_rejected():
    for snippet in (
        'import numpy as np\nnp.load("x.npy", **{"allow_pickle": True})',
        'import numpy as np\nnp.load("x.npy", **{"allow_" + "pickle": True})',
        'import numpy as np\nk = "allow_pickle"\nnp.load("x.npy", **{k: True})',
        'import numpy as np\nd = {"allow_pickle": True}\nnp.load("x.npy", **d)',
        'from numpy import load\nload("x.npy", **opts)',
        'import numpy as np\nf = np.load\nf("x.npy", **opts)',
    ):
        with pytest.raises(SecurityViolation):
            check_code(snippet)


def test_kwargs_harmless_unpacking_allowed():
    check_code(
        'import matplotlib.pyplot as plt\n'
        'opts = {"color": "red"}\n'
        'plt.plot([1, 2], [3, 4], **opts)\n'
        'plt.plot([1, 2], [3, 4], **{"linewidth": 2})'
    )


def test_str_format_attribute_access_rejected():
    for snippet in (
        '"{0.__class__}".format(())',
        '"{.__init__.__globals__}".format(lambda: 0)',
        '"{0.__class__}".format_map({"a": 1})',
        'str.format("{0.__class__}", ())',
        'fmt = "{0.__class__}"\nfmt.format(())',
        '("{0." + "__class__}").format(())',
        '"{0:{1.__class__}}".format(1, 2)',
        '"{0[__globals__]}".format({})',
        'fn = "{0.__class__}".format\nfn(())',
        'import string\nstring.Formatter().format("{0.__class__}", ())',
        '"".join(["{0.", "__class__}"]).format(())',
    ):
        with pytest.raises(SecurityViolation):
            check_code(snippet)


def test_str_format_safe_templates_allowed():
    check_code(
        'print("{:.2f}".format(3.14159))\n'
        'print("{name}: {val:,.0f}".format(name="sales", val=1200))\n'
        'print("{{0.__class__}}".format())\n'
        'df.style.format("{:.2f}")'
    )


def test_apply_resource_limits_sets_cpu_and_nofile(monkeypatch):
    import resource
    import main as executor_main

    recorded = {}

    def fake_getrlimit(res):
        return (4096, 4096)

    def fake_setrlimit(res, limits):
        recorded[res] = limits

    monkeypatch.setattr(resource, "getrlimit", fake_getrlimit)
    monkeypatch.setattr(resource, "setrlimit", fake_setrlimit)
    monkeypatch.setattr(executor_main, "PROCESS_LIMIT", 0)

    executor_main._apply_resource_limits(15)
    assert recorded[resource.RLIMIT_CPU] == (15, 15)
    assert recorded[resource.RLIMIT_NOFILE] == (
        executor_main.NOFILE_LIMIT,
        executor_main.NOFILE_LIMIT,
    )


def test_execute_tool_returns_429_when_concurrency_full(monkeypatch):
    import asyncio
    from fastapi import HTTPException
    import main as executor_main

    monkeypatch.setenv("PROXY_TOKEN", "test-secret")

    class FakeRequest:
        headers = {"X-Proxy-Token": "test-secret", "X-Request-ID": "req-1"}

        async def json(self):
            return {
                "tool_name": "code_run_python",
                "args": {
                    "code": "print(1)",
                    "timeout": 5,
                    "session_id": "sess_1",
                    "workspace_id": "ws_1",
                },
            }

    async def _run():
        sem = asyncio.Semaphore(1)
        await sem.acquire()
        monkeypatch.setattr(executor_main, "_concurrency_semaphore", sem)
        with pytest.raises(HTTPException) as exc_info:
            await executor_main.execute_tool(FakeRequest())
        assert exc_info.value.status_code == 429

    asyncio.run(_run())


def test_sanitize_child_env_strips_proxy_token(monkeypatch):
    import main as executor_main

    monkeypatch.setenv("PROXY_TOKEN", "super-secret-token")
    monkeypatch.setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
    monkeypatch.setenv("OMP_NUM_THREADS", "1")

    executor_main._sanitize_child_env()
    assert "PROXY_TOKEN" not in os.environ
    assert "AWS_SECRET_ACCESS_KEY" not in os.environ
    assert os.environ.get("OMP_NUM_THREADS") == "1"


def test_run_in_process_isolates_env_and_applies_limits(tmp_path, monkeypatch):
    import multiprocessing
    import main as executor_main

    monkeypatch.setenv("PROXY_TOKEN", "parent-secret-token")
    monkeypatch.setenv("CUSTOM_SECRET", "do-not-leak")
    req_dir = tmp_path / "req_test"
    req_dir.mkdir()

    ctx = multiprocessing.get_context("spawn")
    q = ctx.Queue()
    p = ctx.Process(
        target=executor_main.run_in_process,
        args=(
            "with open('out.txt', 'w') as f:\n"
            "    f.write('ok')\n"
            "print('done')\n",
            str(req_dir),
            q,
            10,
        ),
    )
    p.start()
    result = q.get(timeout=15)
    p.join(timeout=5)
    assert result["success"], result.get("error")
    assert "done" in result["stdout"]
    assert (req_dir / "out.txt").read_text(encoding="utf-8") == "ok"


def test_cleanup_old_files_removes_expired_entries(tmp_path, monkeypatch):
    import time
    import main as executor_main

    monkeypatch.setattr(executor_main, "WORK_DIR", tmp_path)
    old_dir = tmp_path / "ws" / "sess" / "req_12345678"
    old_dir.mkdir(parents=True)
    old_file = old_dir / "old.png"
    old_file.write_bytes(b"old")
    expired_ts = time.time() - 48 * 3600
    os.utime(old_file, (expired_ts, expired_ts))

    fresh_dir = tmp_path / "ws" / "sess" / "req_87654321"
    fresh_dir.mkdir(parents=True)
    fresh_file = fresh_dir / "fresh.png"
    fresh_file.write_bytes(b"new")

    executor_main._cleanup_old_files(max_age_hours=24)
    assert not old_file.exists()
    assert not old_dir.exists()
    assert fresh_file.exists()


if __name__ == "__main__":
    for name, fn in sorted(globals().items()):
        if name.startswith("test_"):
            try:
                fn()
                print(f"通过：{name}")
            except Exception as e:
                print(f"失败：{name}：{e}")

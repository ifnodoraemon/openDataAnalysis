package service

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConvertHTMLToDOCXUsesSandboxAndCleansUpTempDir(t *testing.T) {
	tempRoot := t.TempDir()
	svc := &FileService{TempDir: tempRoot}

	prevRunner := runDOCXCommand
	t.Cleanup(func() { runDOCXCommand = prevRunner })

	var seenName string
	var seenArgs []string
	var seenWorkdir string
	var seenWorkdirMode os.FileMode
	var seenInputMode os.FileMode

	runDOCXCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		seenName = name
		seenArgs = append([]string(nil), args...)

		inputPath := args[0]
		seenWorkdir = filepath.Dir(inputPath)
		dirInfo, err := os.Stat(seenWorkdir)
		if err != nil {
			return nil, err
		}
		seenWorkdirMode = dirInfo.Mode().Perm()

		inputInfo, err := os.Stat(inputPath)
		if err != nil {
			return nil, err
		}
		seenInputMode = inputInfo.Mode().Perm()

		var outputPath string
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "--output" {
				outputPath = args[i+1]
				break
			}
		}
		if err := os.WriteFile(outputPath, []byte("PK-docx-bytes"), 0o600); err != nil {
			return nil, err
		}
		return nil, nil
	}

	body, filename, err := svc.ConvertHTMLToDOCX(context.Background(), "Q1-Report", "<html><body><p>ok</p></body></html>")
	if err != nil {
		t.Fatalf("ConvertHTMLToDOCX failed: %v", err)
	}
	if string(body) != "PK-docx-bytes" {
		t.Fatalf("unexpected docx bytes: %q", string(body))
	}
	if filename != "Q1-Report.docx" {
		t.Fatalf("unexpected filename: %q", filename)
	}

	_, fallbackFilename, err := svc.ConvertHTMLToDOCX(context.Background(), "Q1 报告", "<html><body><p>ok</p></body></html>")
	if err != nil {
		t.Fatalf("ConvertHTMLToDOCX fallback filename failed: %v", err)
	}
	if fallbackFilename != "report.docx" {
		t.Fatalf("expected non-ASCII title to fall back to report.docx, got %q", fallbackFilename)
	}
	if seenName != "pandoc" {
		t.Fatalf("expected pandoc command, got %q", seenName)
	}

	hasSandbox := false
	for _, arg := range seenArgs {
		if arg == "--sandbox" {
			hasSandbox = true
		}
		if arg == "--self-contained" {
			t.Fatalf("did not expect deprecated --self-contained flag, got args %v", seenArgs)
		}
	}
	if !hasSandbox {
		t.Fatalf("expected --sandbox flag, got args %v", seenArgs)
	}
	if seenWorkdirMode != 0o700 {
		t.Fatalf("expected workdir permissions 0700, got %o", seenWorkdirMode)
	}
	if seenInputMode != 0o600 {
		t.Fatalf("expected input HTML permissions 0600, got %o", seenInputMode)
	}
	if _, err := os.Stat(seenWorkdir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected temp workdir %q to be cleaned up, stat err=%v", seenWorkdir, err)
	}
}

func TestConvertHTMLToDOCXCleansUpOnFailure(t *testing.T) {
	tempRoot := t.TempDir()
	svc := &FileService{TempDir: tempRoot}

	prevRunner := runDOCXCommand
	t.Cleanup(func() { runDOCXCommand = prevRunner })

	var seenWorkdir string
	runDOCXCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		seenWorkdir = filepath.Dir(args[0])
		return []byte("pandoc error"), errors.New("exit 1")
	}

	_, _, err := svc.ConvertHTMLToDOCX(context.Background(), "report", "<p>hi</p>")
	if err == nil || !strings.Contains(err.Error(), "pandoc error") {
		t.Fatalf("expected pandoc error, got %v", err)
	}
	if _, statErr := os.Stat(seenWorkdir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected temp workdir %q to be cleaned up on failure, stat err=%v", seenWorkdir, statErr)
	}
}

func TestConvertHTMLToDOCXWithPandocBinaryIfPresent(t *testing.T) {
	if _, err := exec.LookPath("pandoc"); err != nil {
		t.Skip("pandoc not installed in test environment")
	}

	svc := &FileService{TempDir: t.TempDir()}
	body, filename, err := svc.ConvertHTMLToDOCX(context.Background(), "smoke", "<!DOCTYPE html><html><body><h1>Hello</h1><p>World</p></body></html>")
	if err != nil {
		if strings.Contains(err.Error(), "Could not find data file") {
			t.Skipf("pandoc binary in environment was built without embedded docx data files for --sandbox: %v", err)
		}
		t.Fatalf("real pandoc conversion failed: %v", err)
	}
	if filename != "smoke.docx" {
		t.Fatalf("unexpected filename: %q", filename)
	}
	if !bytes.HasPrefix(body, []byte("PK\x03\x04")) {
		t.Fatalf("expected docx output to be a valid zip archive, got %d bytes", len(body))
	}
}

package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type docxCommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

var runDOCXCommand docxCommandRunner = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func (s *FileService) ConvertHTMLToDOCX(ctx context.Context, title, html string) ([]byte, string, error) {
	if strings.TrimSpace(html) == "" {
		return nil, "", fmt.Errorf("report HTML cannot be empty")
	}

	tempRoot := strings.TrimSpace(s.TempDir)
	if tempRoot == "" {
		tempRoot = os.TempDir()
	}
	if err := os.MkdirAll(tempRoot, 0o700); err != nil {
		return nil, "", fmt.Errorf("failed to create export temp directory: %w", err)
	}

	workdir, err := os.MkdirTemp(tempRoot, "report-export-*")
	if err != nil {
		return nil, "", fmt.Errorf("failed to create export working directory: %w", err)
	}
	defer os.RemoveAll(workdir)
	if err := os.Chmod(workdir, 0o700); err != nil {
		return nil, "", fmt.Errorf("failed to secure export working directory: %w", err)
	}

	inputPath := filepath.Join(workdir, "report.html")
	outputPath := filepath.Join(workdir, "report.docx")
	if err := os.WriteFile(inputPath, []byte(html), 0o600); err != nil {
		return nil, "", fmt.Errorf("failed to write temp HTML: %w", err)
	}

	// Validate that inputPath does not contain path traversal sequences.
	if strings.Contains(inputPath, "..") {
		return nil, "", fmt.Errorf("input path contains path traversal")
	}

	args := []string{inputPath, "--from=html", "--to=docx", "--output", outputPath, "--sandbox"}
	if output, err := runDOCXCommand(ctx, "pandoc", args...); err != nil {
		message := strings.TrimSpace(string(output))
		if message == "" {
			message = err.Error()
		}
		return nil, "", fmt.Errorf("pandoc DOCX conversion failed: %s", message)
	}

	body, err := os.ReadFile(outputPath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to read DOCX output: %w", err)
	}

	filename := sanitizeFilename(strings.TrimSpace(title))
	if filename == "" || filename == "upload.bin" {
		filename = "report"
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext != ".docx" {
		filename = strings.TrimSuffix(filename, filepath.Ext(filename)) + ".docx"
	}

	return body, filename, nil
}

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ifnodoraemon/openDataAnalysis/domain"
	"github.com/ifnodoraemon/openDataAnalysis/internal/idgen"
	"github.com/ifnodoraemon/openDataAnalysis/repository"
	"github.com/ifnodoraemon/openDataAnalysis/storage"
)

type UploadFileInput struct {
	UserID      string
	WorkspaceID string
	SessionID   string
	FileName    string
	ContentType string
	Size        int64
	Body        io.Reader
}

type FileService struct {
	Storage       storage.ObjectStorage
	FileRepo      repository.FileRepository
	ReportRepo    repository.ReportRepository
	WorkspaceRepo repository.WorkspaceRepository
	TxManager     repository.TxManager
	TempDir       string
}

func (s *FileService) Upload(ctx context.Context, in UploadFileInput) (*domain.File, error) {
	ok, err := s.WorkspaceRepo.IsMember(ctx, in.WorkspaceID, in.UserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("user not authorized to access workspace")
	}

	fileID := idgen.Prefixed("f_")
	key := SourceFileKey(in.WorkspaceID, fileID, sanitizeFilename(in.FileName))
	obj, err := s.Storage.Put(ctx, storage.PutObjectRequest{
		Key:         key,
		Body:        in.Body,
		Size:        in.Size,
		ContentType: in.ContentType,
		Metadata: map[string]string{
			"workspace_id": in.WorkspaceID,
			"session_id":   in.SessionID,
			"uploaded_by":  in.UserID,
			"file_id":      fileID,
		},
	})
	if err != nil {
		return nil, err
	}

	now := time.Now()
	file := &domain.File{
		ID:          fileID,
		WorkspaceID: in.WorkspaceID,
		UploadedBy:  in.UserID,
		// DisplayName flows into agent-visible output (pending file
		// listings) and data source names; persist the sanitized value so
		// display_name is never raw user-controlled text.
		DisplayName:     sanitizeFilename(in.FileName),
		Purpose:         domain.FilePurposeSource,
		ContentType:     in.ContentType,
		SizeBytes:       obj.Size,
		StorageProvider: obj.Provider,
		Bucket:          obj.Bucket,
		StorageKey:      obj.Key,
		Checksum:        obj.ETag,
		Status:          domain.FileStatusUploaded,
		Visibility:      domain.FileVisibilityPrivate,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.FileRepo.Create(ctx, file); err != nil {
		return nil, errors.Join(err, s.Storage.Delete(ctx, obj.Key))
	}
	if err := s.FileRepo.AttachFilesToSession(ctx, in.SessionID, []string{file.ID}); err != nil {
		return nil, errors.Join(err, s.Storage.Delete(ctx, obj.Key), s.FileRepo.Delete(ctx, file.ID))
	}
	return file, nil
}

func (s *FileService) GetSessionFiles(ctx context.Context, sessionID string) ([]domain.File, error) {
	return s.FileRepo.ListBySession(ctx, sessionID)
}

func (s *FileService) GetFile(ctx context.Context, fileID string) (*domain.File, error) {
	return s.FileRepo.GetByID(ctx, fileID)
}

func (s *FileService) MaterializeToTemp(ctx context.Context, sessionID, workspaceID, fileID string) (string, *domain.File, error) {
	file, err := s.FileRepo.GetByID(ctx, fileID)
	if err != nil {
		return "", nil, err
	}
	if file.WorkspaceID != workspaceID {
		return "", nil, fmt.Errorf("file does not belong to current workspace")
	}

	sessionFiles, err := s.GetSessionFiles(ctx, sessionID)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read session file list: %w", err)
	}
	found := false
	for _, sf := range sessionFiles {
		if sf.ID == fileID {
			found = true
			break
		}
	}
	if !found {
		return "", nil, fmt.Errorf("security block: cannot access file not mounted in current session")
	}

	reader, err := s.Storage.Get(ctx, file.StorageKey)
	if err != nil {
		return "", nil, err
	}
	defer reader.Close()

	if err := os.MkdirAll(s.TempDir, 0o755); err != nil {
		return "", nil, fmt.Errorf("failed to create temp directory: %w", err)
	}

	displayName := sanitizeFilename(file.DisplayName)
	ext := filepath.Ext(displayName)
	dest, err := os.CreateTemp(s.TempDir, fmt.Sprintf("%s-%s-*%s", file.ID, strings.TrimSuffix(displayName, ext), ext))
	if err != nil {
		return "", nil, fmt.Errorf("failed to create temp file: %w", err)
	}
	tempPath := dest.Name()

	if _, err := io.Copy(dest, reader); err != nil {
		_ = dest.Close()
		_ = os.Remove(tempPath)
		return "", nil, fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := dest.Close(); err != nil {
		_ = os.Remove(tempPath)
		return "", nil, fmt.Errorf("failed to close temp file: %w", err)
	}

	return tempPath, file, nil
}

type SaveReportInput struct {
	UserID      string
	WorkspaceID string
	SessionID   string
	RunID       string
	HTML        string
	Snapshot    domain.ReportSnapshot
}

type SaveArtifactInput struct {
	UserID      string
	WorkspaceID string
	SessionID   string
	RunID       string
	FileName    string
	ContentType string
	Body        io.Reader
	Size        int64
}

func (s *FileService) SaveArtifact(ctx context.Context, in SaveArtifactInput) (*domain.File, error) {
	ok, err := s.WorkspaceRepo.IsMember(ctx, in.WorkspaceID, in.UserID)
	if err != nil || !ok {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("user not authorized to access workspace")
	}
	name := sanitizeFilename(in.FileName)
	fileID := "art_" + uuid.New().String()[:12]
	key := ArtifactKey(in.WorkspaceID, in.RunID, fileID+"-"+name)
	obj, err := s.Storage.Put(ctx, storage.PutObjectRequest{
		Key: key, Body: in.Body, Size: in.Size, ContentType: in.ContentType,
		Metadata: map[string]string{
			"workspace_id": in.WorkspaceID, "session_id": in.SessionID,
			"uploaded_by": in.UserID, "run_id": in.RunID, "file_id": fileID,
		},
	})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	file := &domain.File{
		ID: fileID, WorkspaceID: in.WorkspaceID, UploadedBy: in.UserID,
		DisplayName: name, Purpose: domain.FilePurposeArtifact, ContentType: obj.ContentType,
		SizeBytes: obj.Size, StorageProvider: obj.Provider, Bucket: obj.Bucket,
		StorageKey: obj.Key, Checksum: obj.ETag, Status: domain.FileStatusReady,
		Visibility: domain.FileVisibilityPrivate, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.FileRepo.Create(ctx, file); err != nil {
		return nil, errors.Join(err, s.Storage.Delete(ctx, obj.Key))
	}
	if strings.TrimSpace(in.SessionID) != "" {
		if err := s.FileRepo.AttachFilesToSession(ctx, in.SessionID, []string{file.ID}); err != nil {
			return nil, errors.Join(err, s.Storage.Delete(ctx, obj.Key), s.FileRepo.Delete(ctx, file.ID))
		}
	}
	return file, nil
}

func (s *FileService) DeleteReportFile(ctx context.Context, fileID string, runID string) error {
	var cleanupErrors []error
	if s.ReportRepo != nil {
		report, err := s.ReportRepo.GetByRunID(ctx, runID)
		if err != nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("load report cleanup target: %w", err))
		} else if report == nil {
			cleanupErrors = append(cleanupErrors, fmt.Errorf("report repository returned an empty cleanup target"))
		} else {
			if err := s.Storage.Delete(ctx, report.HTMLStorageKey); err != nil {
				cleanupErrors = append(cleanupErrors, fmt.Errorf("delete report object: %w", err))
			}
			if err := s.ReportRepo.Delete(ctx, report.ID); err != nil {
				cleanupErrors = append(cleanupErrors, fmt.Errorf("delete report metadata: %w", err))
			}
		}
	}
	file, err := s.FileRepo.GetByID(ctx, fileID)
	if err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("load report file cleanup target: %w", err))
	} else if file == nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("file repository returned an empty report cleanup target"))
	} else if err := s.FileRepo.Delete(ctx, file.ID); err != nil {
		cleanupErrors = append(cleanupErrors, fmt.Errorf("delete report file metadata: %w", err))
	}
	return errors.Join(cleanupErrors...)
}

func (s *FileService) withTx(ctx context.Context, fn func(repos repository.TxRepositories) error) error {
	if s.TxManager != nil {
		return s.TxManager.WithTx(ctx, fn)
	}
	return fn(repository.TxRepositories{
		Files:   s.FileRepo,
		Reports: s.ReportRepo,
	})
}

func (s *FileService) SaveReportHTML(ctx context.Context, in SaveReportInput) (*domain.File, error) {
	ok, err := s.WorkspaceRepo.IsMember(ctx, in.WorkspaceID, in.UserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("user not authorized to access workspace")
	}

	var snapshotJSON []byte
	if s.ReportRepo != nil {
		snapshotJSON, err = json.Marshal(in.Snapshot)
		if err != nil {
			return nil, fmt.Errorf("failed to serialize report snapshot: %w", err)
		}
	}

	fileID := "rep_" + in.RunID
	displayName := "report-" + in.RunID + ".html"
	body := []byte(in.HTML)
	key := fmt.Sprintf("workspaces/%s/runs/%s/report/report-%s.html", in.WorkspaceID, in.RunID, uuid.New().String()[:12])

	obj, err := s.Storage.Put(ctx, storage.PutObjectRequest{
		Key:         key,
		Body:        bytes.NewReader(body),
		Size:        int64(len(body)),
		ContentType: "text/html; charset=utf-8",
		Metadata: map[string]string{
			"workspace_id": in.WorkspaceID,
			"session_id":   in.SessionID,
			"uploaded_by":  in.UserID,
			"run_id":       in.RunID,
			"file_id":      fileID,
		},
	})
	if err != nil {
		return nil, err
	}

	now := time.Now()
	file := &domain.File{
		ID:              fileID,
		WorkspaceID:     in.WorkspaceID,
		UploadedBy:      in.UserID,
		DisplayName:     displayName,
		Purpose:         domain.FilePurposeReport,
		ContentType:     obj.ContentType,
		SizeBytes:       obj.Size,
		StorageProvider: obj.Provider,
		Bucket:          obj.Bucket,
		StorageKey:      obj.Key,
		Checksum:        obj.ETag,
		Status:          domain.FileStatusReady,
		Visibility:      domain.FileVisibilityPrivate,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	var oldKeys []string
	if err := s.withTx(ctx, func(repos repository.TxRepositories) error {
		if repos.Reports != nil {
			existing, err := repos.Reports.GetByRunID(ctx, in.RunID)
			if err != nil && !errors.Is(err, repository.ErrNotFound) {
				return fmt.Errorf("failed to inspect the existing report for this task: %w", err)
			}
			if existing != nil {
				if existing.HTMLStorageKey != "" {
					oldKeys = append(oldKeys, existing.HTMLStorageKey)
				}
				if err := repos.Reports.Delete(ctx, existing.ID); err != nil {
					return fmt.Errorf("failed to replace the existing report for this task: %w", err)
				}
			}
		}
		if repos.Files != nil {
			existingFile, err := repos.Files.GetByID(ctx, fileID)
			if err == nil && existingFile != nil {
				if existingFile.StorageKey != "" {
					oldKeys = append(oldKeys, existingFile.StorageKey)
				}
				if err := repos.Files.Delete(ctx, fileID); err != nil {
					return fmt.Errorf("failed to replace the existing report file for this task: %w", err)
				}
			} else if err != nil && !errors.Is(err, repository.ErrNotFound) {
				return fmt.Errorf("failed to inspect the existing report file: %w", err)
			}
		}

		if err := repos.Files.Create(ctx, file); err != nil {
			return err
		}
		if repos.Reports != nil {
			report := &domain.Report{
				ID:                  "report_" + in.RunID,
				RunID:               in.RunID,
				WorkspaceID:         in.WorkspaceID,
				Title:               in.Snapshot.Title,
				Author:              in.Snapshot.Author,
				HTMLStorageProvider: obj.Provider,
				HTMLBucket:          obj.Bucket,
				HTMLStorageKey:      obj.Key,
				SnapshotJSON:        string(snapshotJSON),
				CreatedAt:           now,
			}
			if err := repos.Reports.Create(ctx, report); err != nil {
				return fmt.Errorf("failed to save report metadata: %w", err)
			}
		}
		return nil
	}); err != nil {
		return nil, errors.Join(err, s.Storage.Delete(ctx, obj.Key))
	}

	seen := make(map[string]struct{}, len(oldKeys))
	for _, oldKey := range oldKeys {
		if oldKey == "" || oldKey == obj.Key {
			continue
		}
		if _, ok := seen[oldKey]; ok {
			continue
		}
		seen[oldKey] = struct{}{}
		if delErr := s.Storage.Delete(ctx, oldKey); delErr != nil {
			log.Printf("delete superseded report object failed run_id=%s key=%s err=%v", in.RunID, oldKey, delErr)
		}
	}
	return file, nil
}

func (s *FileService) OpenForDownload(ctx context.Context, userID, workspaceID, fileID string) (io.ReadCloser, *domain.File, error) {
	ok, err := s.WorkspaceRepo.IsMember(ctx, workspaceID, userID)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fmt.Errorf("user not authorized to access workspace")
	}

	file, err := s.FileRepo.GetByID(ctx, fileID)
	if err != nil {
		return nil, nil, err
	}
	if file.WorkspaceID != workspaceID {
		return nil, nil, fmt.Errorf("file does not belong to current workspace")
	}

	reader, err := s.Storage.Get(ctx, file.StorageKey)
	if err != nil {
		return nil, nil, err
	}
	return reader, file, nil
}

func (s *FileService) OpenStoredObject(ctx context.Context, userID, workspaceID, storageKey string) (io.ReadCloser, error) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(workspaceID) != workspaceID {
		return nil, fmt.Errorf("workspace_id must be a non-empty exact value")
	}
	if strings.TrimSpace(storageKey) == "" || strings.TrimSpace(storageKey) != storageKey || strings.Contains(storageKey, "\\") {
		return nil, fmt.Errorf("storage_key must be a non-empty exact value")
	}
	cleanKey := path.Clean(strings.TrimPrefix(storageKey, "/"))
	expectedPrefix := "workspaces/" + workspaceID + "/"
	if storageKey != cleanKey || !strings.HasPrefix(cleanKey, expectedPrefix) || strings.Contains(cleanKey, "..") {
		return nil, fmt.Errorf("storage key is outside current workspace")
	}
	ok, err := s.WorkspaceRepo.IsMember(ctx, workspaceID, userID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("user not authorized to access workspace")
	}
	return s.Storage.Get(ctx, storageKey)
}

// safeFilenamePattern allows Unicode letters and digits (e.g. Chinese
// filenames) plus `_`, `.`, and `-`. Everything else — path separators,
// shell/URI metacharacters, whitespace, control characters, and Unicode
// format characters (zero-width, bidi overrides, BOM) — is rejected, which
// restores the allowlist semantics the earlier blocklist approach lost.
var safeFilenamePattern = regexp.MustCompile(`^[\p{L}\p{N}_.-]+$`)

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(filepath.Base(name))
	if name == "" || name == "." || name == ".." || len(name) > 128 || !safeFilenamePattern.MatchString(name) {
		return "upload.bin"
	}
	return name
}

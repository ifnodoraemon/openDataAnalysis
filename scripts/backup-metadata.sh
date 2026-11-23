#!/bin/bash
set -euo pipefail

METADATA_STORE="${METADATA_STORE:-sqlite}"
POSTGRES_DSN="${POSTGRES_DSN:-}"
DB_PATH="${METADATA_DB_PATH:-./data/metadata/app.db}"
BACKUP_DIR="${BACKUP_DIR:-./data/backups}"
MAX_BACKUPS="${MAX_BACKUPS:-7}"

mkdir -p "$BACKUP_DIR"

TIMESTAMP=$(date +%Y%m%d_%H%M%S)

rotate_backups() {
  local pattern="$1"
  local count
  count=$(find "$BACKUP_DIR" -maxdepth 1 -type f -name "$pattern" | wc -l | tr -d ' ')
  if [ "$count" -gt "$MAX_BACKUPS" ]; then
    ls -1t "$BACKUP_DIR"/$pattern | tail -n +$((MAX_BACKUPS + 1)) | xargs rm -f
  fi
}

if [ "$METADATA_STORE" = "postgres" ] || [ -n "$POSTGRES_DSN" ]; then
  if [ -z "$POSTGRES_DSN" ]; then
    echo "错误：METADATA_STORE=postgres 但未配置 POSTGRES_DSN" >&2
    exit 1
  fi
  if ! command -v pg_dump >/dev/null 2>&1; then
    echo "错误：未找到 pg_dump 命令，无法备份 Postgres 元数据" >&2
    exit 1
  fi

  BACKUP_FILE="$BACKUP_DIR/metadata_${TIMESTAMP}.sql"
  if ! pg_dump --no-owner --no-acl --dbname="$POSTGRES_DSN" -f "$BACKUP_FILE"; then
    rm -f "$BACKUP_FILE"
    echo "错误：pg_dump 备份失败" >&2
    exit 1
  fi

  gzip -f "$BACKUP_FILE"
  rotate_backups "metadata_*.sql.gz"
  echo "备份完成：${BACKUP_FILE}.gz"
  exit 0
fi

BACKUP_FILE="$BACKUP_DIR/metadata_${TIMESTAMP}.db"

if [ ! -f "$DB_PATH" ]; then
  echo "未找到元数据数据库：$DB_PATH" >&2
  exit 1
fi

if ! command -v sqlite3 >/dev/null 2>&1; then
  echo "错误：未找到 sqlite3 命令，无法备份 SQLite 元数据" >&2
  exit 1
fi

if ! sqlite3 "$DB_PATH" ".backup('$BACKUP_FILE')"; then
  rm -f "$BACKUP_FILE"
  echo "错误：SQLite 备份失败" >&2
  exit 1
fi

gzip -f "$BACKUP_FILE"
rotate_backups "metadata_*.db.gz"
echo "备份完成：${BACKUP_FILE}.gz"

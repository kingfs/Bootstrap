package gitrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// mirrorIndexPath 是 mirror 索引的固定位置：<mirror.root>/.bootstrap/mirrors.db。
// 与 repo.root 下的 repos.db 对称，索引跟随各自的根目录，便于 `--root` 覆盖。
func mirrorIndexPath(root string) string {
	return filepath.Join(root, ".bootstrap", "mirrors.db")
}

func openMirrorIndex(ctx context.Context, root string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(mirrorIndexPath(root)), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", mirrorIndexPath(root))
	if err != nil {
		return nil, err
	}
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS mirrors (
		path TEXT PRIMARY KEY,
		origin TEXT NOT NULL DEFAULT '',
		default_branch TEXT NOT NULL DEFAULT '',
		refs INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT (unixepoch())
	)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// ErrNoMirrorIndex 表示还没有建立 mirror 索引；读取索引不能偷偷扫描目录。
var ErrNoMirrorIndex = errors.New("mirror index missing; run `bs mirror scan` first")

// LoadMirrorIndex 只读 mirrors.db，不创建目录或数据库。
func LoadMirrorIndex(ctx context.Context, root string) ([]MirrorStatus, error) {
	if _, err := os.Stat(mirrorIndexPath(root)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoMirrorIndex
		}
		return nil, fmt.Errorf("stat mirror index: %w", err)
	}
	absolute, err := filepath.Abs(mirrorIndexPath(root))
	if err != nil {
		return nil, fmt.Errorf("resolve mirror index: %w", err)
	}
	uriPath := filepath.ToSlash(absolute)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro"}).String())
	if err != nil {
		return nil, fmt.Errorf("open mirror index: %w", err)
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT path,origin,default_branch,refs FROM mirrors ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MirrorStatus
	for rows.Next() {
		var st MirrorStatus
		if err := rows.Scan(&st.Path, &st.Origin, &st.DefaultBranch, &st.Refs); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// SaveMirrorIndex 以事务方式重建 mirrors.db。
func SaveMirrorIndex(ctx context.Context, root string, entries []MirrorStatus) error {
	db, err := openMirrorIndex(ctx, root)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, `DELETE FROM mirrors`); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO mirrors(path,origin,default_branch,refs) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		if _, err = stmt.ExecContext(ctx, e.Path, e.Origin, e.DefaultBranch, e.Refs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

package cachestore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/fsx"
)

// ErrReadOnly 表示当前处于只读模式（如 dry-run），不允许向缓存目录写入文件。
var ErrReadOnly = errors.New("cachestore: read-only")

var providerNameRE = regexp.MustCompile(`^[a-z0-9_]+$`)

// Store 管理 <root>/cache/providers/<provider>/<CODE>.{html,json} 本地快照缓存。
type Store struct {
	root     string
	readOnly bool
}

// New 创建指向指定扫描根目录的缓存存储实例。
func New(root string, readOnly bool) Store {
	r := strings.TrimSpace(root)
	if r != "" {
		r = filepath.Clean(r)
	}
	return Store{
		root:     r,
		readOnly: readOnly,
	}
}

// ReadHTML 读取原始 HTML 缓存；若缓存文件不存在返回 (nil, false, nil)。
func (s Store) ReadHTML(provider, code string) ([]byte, bool, error) {
	return s.readEntry(provider, code, ".html")
}

// ReadJSON 读取解析后的元数据 JSON 缓存；若缓存文件不存在返回 (nil, false, nil)。
func (s Store) ReadJSON(provider, code string) ([]byte, bool, error) {
	return s.readEntry(provider, code, ".json")
}

// WriteHTML 以原子覆盖方式写入原始 HTML 缓存；只读模式下返回 ErrReadOnly。
func (s Store) WriteHTML(provider, code string, html []byte) error {
	return s.writeEntry(provider, code, ".html", html)
}

// WriteJSON 以原子覆盖方式写入元数据 JSON 缓存；只读模式下返回 ErrReadOnly。
func (s Store) WriteJSON(provider, code string, data []byte) error {
	return s.writeEntry(provider, code, ".json", data)
}

func (s Store) readEntry(provider, code, ext string) ([]byte, bool, error) {
	dir, name, err := s.entryLocation(provider, code, ext)
	if err != nil {
		return nil, false, err
	}
	full := filepath.Join(dir, name)
	if err := fsx.CheckParentDir(full); err != nil {
		return nil, false, err
	}
	fi, err := os.Lstat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if !fi.Mode().IsRegular() {
		return nil, false, &fsx.PathTypeConflictError{
			Path: full,
			Want: "regular file",
			Got:  fsx.FileModeKind(fi.Mode()),
		}
	}
	b, err := os.ReadFile(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return b, true, nil
}

func (s Store) writeEntry(provider, code, ext string, data []byte) error {
	if s.readOnly {
		return ErrReadOnly
	}
	dir, name, err := s.entryLocation(provider, code, ext)
	if err != nil {
		return err
	}
	return fsx.WriteFileAtomicReplace(dir, name, data)
}

func (s Store) entryLocation(provider, code, ext string) (dir, name string, err error) {
	if s.root == "" {
		return "", "", errors.New("cachestore: root 不能为空")
	}
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" || !providerNameRE.MatchString(p) {
		return "", "", fmt.Errorf("非法 provider 名称：%q", provider)
	}
	c, ok := protocol.ParseCode(code)
	if !ok {
		return "", "", fmt.Errorf("非法作品编号：%q", code)
	}
	return filepath.Join(s.root, "cache", "providers", p), c + ext, nil
}

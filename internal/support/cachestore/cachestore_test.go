package cachestore_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/John-Robertt/AVMC/internal/support/cachestore"
	"github.com/John-Robertt/AVMC/internal/support/fsx"
)

func TestStoreReadWriteAndReadOnly(t *testing.T) {
	root := t.TempDir()

	// 只读模式下读取缺失缓存不报错，写入必须返回 ErrReadOnly 且不创建 cache 目录。
	ro := cachestore.New(root, true)
	if b, ok, err := ro.ReadJSON("javbus", "CAWD-895"); err != nil || ok || b != nil {
		t.Fatalf("缺失缓存期望 (nil, false, nil)，实际 (%v, %v, %v)", b, ok, err)
	}
	if err := ro.WriteHTML("javbus", "CAWD-895", []byte("<html/>")); !errors.Is(err, cachestore.ErrReadOnly) {
		t.Fatalf("只读写入 HTML 期望 ErrReadOnly，实际 %v", err)
	}
	if err := ro.WriteJSON("javbus", "CAWD-895", []byte(`{}`)); !errors.Is(err, cachestore.ErrReadOnly) {
		t.Fatalf("只读写入 JSON 期望 ErrReadOnly，实际 %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "cache")); !os.IsNotExist(err) {
		t.Fatalf("只读模式不应创建 cache 目录，实际 err=%v", err)
	}

	// 可写模式支持首尾空白与大小写 provider 规范化，并支持覆盖更新。
	rw := cachestore.New(root, false)
	if err := rw.WriteHTML(" JavBus ", " CAWD-895 ", []byte("<html>v1</html>")); err != nil {
		t.Fatalf("WriteHTML 失败: %v", err)
	}
	if err := rw.WriteJSON("javbus", "CAWD-895", []byte(`{"code":"CAWD-895"}`)); err != nil {
		t.Fatalf("WriteJSON 失败: %v", err)
	}
	if err := rw.WriteHTML("javbus", "CAWD-895", []byte("<html>v2</html>")); err != nil {
		t.Fatalf("覆盖 WriteHTML 失败: %v", err)
	}

	html, ok, err := ro.ReadHTML("javbus", "CAWD-895")
	if err != nil || !ok || string(html) != "<html>v2</html>" {
		t.Fatalf("ReadHTML 结果不符: got=(%q, %v, %v)", string(html), ok, err)
	}
	js, ok, err := ro.ReadJSON("javbus", "CAWD-895")
	if err != nil || !ok || string(js) != `{"code":"CAWD-895"}` {
		t.Fatalf("ReadJSON 结果不符: got=(%q, %v, %v)", string(js), ok, err)
	}
}

func TestStoreRejectsInvalidKeysAndPathConflicts(t *testing.T) {
	// 零值 Store 与空 root。
	var zero cachestore.Store
	if _, _, err := zero.ReadJSON("javbus", "CAWD-895"); err == nil {
		t.Fatalf("零值 Store 读取应当报错")
	}
	empty := cachestore.New("   ", false)
	if err := empty.WriteJSON("javbus", "CAWD-895", []byte(`{}`)); err == nil {
		t.Fatalf("空 root 写入应当报错")
	}

	root := t.TempDir()
	s := cachestore.New(root, false)
	for _, p := range []string{"", "../etc", "jav/bus", "jav-bus"} {
		if _, _, err := s.ReadJSON(p, "CAWD-895"); err == nil {
			t.Errorf("非法 provider %q 读取应当报错", p)
		}
		if err := s.WriteHTML(p, "CAWD-895", []byte("x")); err == nil {
			t.Errorf("非法 provider %q 写入应当报错", p)
		}
	}
	for _, c := range []string{"", "../CAWD-895", "cawd-895", "INVALID"} {
		if _, _, err := s.ReadHTML("javbus", c); err == nil {
			t.Errorf("非法 code %q 读取应当报错", c)
		}
		if err := s.WriteJSON("javbus", c, []byte("{}")); err == nil {
			t.Errorf("非法 code %q 写入应当报错", c)
		}
	}

	// 缓存文件位置被目录占据时，读/写均返回 PathTypeConflictError。
	conflictPath := filepath.Join(root, "cache", "providers", "javbus", "CAWD-895.json")
	if err := os.MkdirAll(conflictPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReadJSON("javbus", "CAWD-895"); !fsx.IsPathTypeConflict(err) {
		t.Fatalf("目录冲突读取期望 PathTypeConflictError，实际 %v", err)
	}
	if err := s.WriteJSON("javbus", "CAWD-895", []byte("{}")); !fsx.IsPathTypeConflict(err) {
		t.Fatalf("目录冲突写入期望 PathTypeConflictError，实际 %v", err)
	}

	// cache 根目录是普通文件时，读与写均对称返回 PathTypeConflictError。
	root2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(root2, "cache"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	s2 := cachestore.New(root2, false)
	if _, _, err := s2.ReadJSON("javbus", "CAWD-895"); !fsx.IsPathTypeConflict(err) {
		t.Fatalf("cache 为普通文件读取期望 PathTypeConflictError，实际 %v", err)
	}
	if err := s2.WriteJSON("javbus", "CAWD-895", []byte("{}")); !fsx.IsPathTypeConflict(err) {
		t.Fatalf("cache 为普通文件写入期望 PathTypeConflictError，实际 %v", err)
	}
}

func TestStoreConcurrentReadWrite(t *testing.T) {
	s := cachestore.New(t.TempDir(), false)
	if err := s.WriteJSON("javbus", "CAWD-895", []byte(`{"n":0}`)); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				_ = s.WriteJSON("javbus", "CAWD-895", []byte(fmt.Sprintf(`{"n":%d}`, id*10+j)))
				b, ok, err := s.ReadJSON("javbus", "CAWD-895")
				if err != nil || !ok || len(b) == 0 {
					t.Errorf("并发读取异常: ok=%v len=%d err=%v", ok, len(b), err)
				}
			}
		}(i)
	}
	wg.Wait()
}

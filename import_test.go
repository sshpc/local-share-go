package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTempFile 在临时目录写一个文件，返回路径与内容。
func writeTempFile(t *testing.T, dir, name string, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAdoptFileHardlink(t *testing.T) {
	s := newTestStorage(t)
	src := writeTempFile(t, t.TempDir(), "movie.mp4", "BIG-CONTENT")
	id := testIDs[0]

	mode, size, err := s.AdoptFile(src, id)
	if err != nil {
		t.Fatalf("AdoptFile: %v", err)
	}
	if mode != "hardlink" {
		t.Fatalf("同一磁盘应使用硬链接，实际 %q", mode)
	}
	if size != int64(len("BIG-CONTENT")) {
		t.Fatalf("大小 = %d", size)
	}

	// 原文件保留
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("硬链接不应删除原文件: %v", err)
	}

	// 内容正确
	path, err := s.DataPath(id)
	if err != nil {
		t.Fatalf("DataPath: %v", err)
	}
	body, _ := os.ReadFile(path)
	if string(body) != "BIG-CONTENT" {
		t.Fatalf("内容 = %q", body)
	}
}

func TestAdoptFilePreservesOriginalIndependently(t *testing.T) {
	s := newTestStorage(t)
	src := writeTempFile(t, t.TempDir(), "a.txt", "original")
	id := testIDs[1]

	if _, _, err := s.AdoptFile(src, id); err != nil {
		t.Fatal(err)
	}

	// 修改原文件不应影响已导入的内容（硬链接会共享内容，这是预期语义；
	// 这里只验证删除已导入目录不会连带删掉原文件的目录项）
	path, _ := s.DataPath(id)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("删除导入内容不应影响原文件: %v", err)
	}
}

func TestAdoptFileRejectsMissingAndDir(t *testing.T) {
	s := newTestStorage(t)

	if _, _, err := s.AdoptFile(filepath.Join(t.TempDir(), "nope.txt"), testIDs[0]); err == nil {
		t.Fatal("不存在的文件应报错")
	}

	dir := t.TempDir()
	if _, _, err := s.AdoptFile(dir, testIDs[1]); err == nil {
		t.Fatal("目录应被拒绝")
	}
}

func TestAdoptFileRejectsBadID(t *testing.T) {
	s := newTestStorage(t)
	src := writeTempFile(t, t.TempDir(), "x.txt", "x")
	if _, _, err := s.AdoptFile(src, "../../evil"); err != ErrInvalidID {
		t.Fatalf("非法 ID 应返回 ErrInvalidID，实际 %v", err)
	}
}

func TestImportHandler(t *testing.T) {
	s := newTestStorage(t)
	src := writeTempFile(t, t.TempDir(), "报告 2026.pdf", "PDF-BYTES")

	app := &App{store: s, tpl: testTemplates(t), port: 8081}
	form := url.Values{"path": {src}}
	req := httptest.NewRequest(http.MethodPost, "/import", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	app.importHandler(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("导入后应 303 重定向，实际 %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "msg=") {
		t.Fatalf("Location 应带提示: %q", loc)
	}

	// 已出现在文件列表里
	list := s.List(false, 1, 10)
	if list.Total != 1 {
		t.Fatalf("导入后应有 1 个文件，实际 %d", list.Total)
	}
	if list.Files[0].Name != "报告 2026.pdf" {
		t.Fatalf("文件名 = %q", list.Files[0].Name)
	}
	if list.Files[0].Size != int64(len("PDF-BYTES")) {
		t.Fatalf("大小 = %d", list.Files[0].Size)
	}

	// 可以正常下载
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/download/"+list.Files[0].ID, nil)
	req2.SetPathValue("id", list.Files[0].ID)
	app.downloadHandler(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Body.String() != "PDF-BYTES" {
		t.Fatalf("下载结果异常: %d %q", rec2.Code, rec2.Body.String())
	}
}

func TestImportHandlerRejectsEmptyPath(t *testing.T) {
	app := &App{store: newTestStorage(t), tpl: testTemplates(t)}
	req := httptest.NewRequest(http.MethodPost, "/import", strings.NewReader("path="))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	app.importHandler(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("空路径应重定向并提示，实际 %d", rec.Code)
	}
}

func TestImportHandlerRejectsStoreDirFile(t *testing.T) {
	s := newTestStorage(t)
	// 先在存储目录里放一个文件
	id := testIDs[2]
	f, err := s.Create(id)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("inner")
	f.Close()
	inner := filepath.Join(s.Dir(), id, "data")

	app := &App{store: s, tpl: testTemplates(t), port: 8081}
	form := url.Values{"path": {inner}}
	req := httptest.NewRequest(http.MethodPost, "/import", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	app.importHandler(rec, req)

	loc := rec.Header().Get("Location")
	msg := strings.ReplaceAll(loc, "+", " ")
	if !strings.Contains(msg, "无需重复导入") && !strings.Contains(loc, "%E6%97%A0%E9%9C%80") {
		t.Fatalf("存储目录内的文件应被拒绝，Location=%q", loc)
	}
}

func TestImportHandlerStripsQuotes(t *testing.T) {
	s := newTestStorage(t)
	src := writeTempFile(t, t.TempDir(), "quoted.txt", "q")

	app := &App{store: s, tpl: testTemplates(t), port: 8081}
	// Windows「复制文件地址」会带引号
	form := url.Values{"path": {`"` + src + `"`}}
	req := httptest.NewRequest(http.MethodPost, "/import", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	app.importHandler(rec, req)

	list := s.List(false, 1, 10)
	if list.Total != 1 {
		t.Fatalf("带引号的路径也应能导入，实际导入 %d 个", list.Total)
	}
}

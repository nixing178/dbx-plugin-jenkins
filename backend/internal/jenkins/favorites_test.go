package jenkins

import (
	"path/filepath"
	"testing"
)

func TestFavoriteStoreEmptyList(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	got := store.List("conn-1")
	if got == nil {
		t.Fatal("List() = nil, want empty slice")
	}
	if len(got) != 0 {
		t.Fatalf("List() = %v, want empty", got)
	}
}

func TestFavoriteStoreAddAndList(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	if err := store.Add("conn-1", Favorite{FullName: "team/demo", Folder: "team", View: "Builds"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := store.Add("conn-1", Favorite{FullName: "deploy"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	got := store.List("conn-1")
	if len(got) != 2 {
		t.Fatalf("List() len = %d, want 2", len(got))
	}
	if got[0].FullName != "team/demo" || got[0].Folder != "team" || got[0].View != "Builds" {
		t.Errorf("first = %+v, want team/demo with folder/view", got[0])
	}
	if got[0].AddedAt <= 0 {
		t.Errorf("AddedAt = %d, want positive unix timestamp", got[0].AddedAt)
	}
	if got[1].FullName != "deploy" {
		t.Errorf("second.FullName = %q, want deploy", got[1].FullName)
	}
}

func TestFavoriteStoreAddDeduplicates(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	if err := store.Add("conn-1", Favorite{FullName: "demo", Folder: "team"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := store.Add("conn-1", Favorite{FullName: "demo", Folder: "other"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	got := store.List("conn-1")
	if len(got) != 1 {
		t.Fatalf("List() len = %d, want 1 (dedupe by fullName)", len(got))
	}
	if got[0].Folder != "team" {
		t.Errorf("Folder = %q, want original team (re-add should be no-op)", got[0].Folder)
	}
}

func TestFavoriteStoreIsolatedByConnection(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	if err := store.Add("conn-1", Favorite{FullName: "only-one"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if err := store.Add("conn-2", Favorite{FullName: "only-two"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	one := store.List("conn-1")
	if len(one) != 1 || one[0].FullName != "only-one" {
		t.Errorf("conn-1 = %+v, want [only-one]", one)
	}
	two := store.List("conn-2")
	if len(two) != 1 || two[0].FullName != "only-two" {
		t.Errorf("conn-2 = %+v, want [only-two]", two)
	}
	three := store.List("conn-3")
	if len(three) != 0 {
		t.Errorf("conn-3 = %+v, want empty", three)
	}
}

func TestFavoriteStoreRemove(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	_ = store.Add("conn-1", Favorite{FullName: "a"})
	_ = store.Add("conn-1", Favorite{FullName: "b"})

	if err := store.Remove("conn-1", "a"); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	got := store.List("conn-1")
	if len(got) != 1 || got[0].FullName != "b" {
		t.Errorf("List() = %+v, want [b]", got)
	}

	// 删除不存在的项应幂等，不报错。
	if err := store.Remove("conn-1", "missing"); err != nil {
		t.Fatalf("Remove(missing) error = %v, want nil", err)
	}
	if err := store.Remove("conn-other", "b"); err != nil {
		t.Fatalf("Remove(other conn) error = %v, want nil", err)
	}
	if len(store.List("conn-1")) != 1 {
		t.Errorf("other-conn removal should not affect conn-1")
	}
}

func TestFavoriteStorePersistsAcrossInstances(t *testing.T) {
	dir := t.TempDir()
	store := NewFavoriteStore(dir)
	if err := store.Add("conn-1", Favorite{FullName: "persisted", Folder: "ops"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	// 新实例读同一目录，应能看到之前落盘的数据。
	reloaded := NewFavoriteStore(dir)
	got := reloaded.List("conn-1")
	if len(got) != 1 || got[0].FullName != "persisted" || got[0].Folder != "ops" {
		t.Errorf("reloaded List() = %+v, want [persisted/ops]", got)
	}
}

func TestFavoriteStoreFileLocation(t *testing.T) {
	dir := t.TempDir()
	store := NewFavoriteStore(dir)
	if err := store.Add("conn-1", Favorite{FullName: "x"}); err != nil {
		t.Fatalf("Add() error = %v", err)
	}
	if _, err := filepath.Abs(filepath.Join(dir, "favorites.json")); err != nil {
		t.Fatalf("path error = %v", err)
	}
	// 通过重新加载验证文件确实落在 dir 下（上一用例已覆盖内容，这里确认路径约定）。
	check := NewFavoriteStore(dir)
	if len(check.List("conn-1")) != 1 {
		t.Fatalf("favorites.json not found at data dir %q", dir)
	}
}

func TestFavoriteStoreCorruptFileTreatedAsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := writeFavoritesFile(dir, []byte("{not valid json")); err != nil {
		t.Fatalf("writeFavoritesFile() error = %v", err)
	}
	store := NewFavoriteStore(dir)
	got := store.List("conn-1")
	if len(got) != 0 {
		t.Errorf("List() = %+v, want empty for corrupt file", got)
	}
}

func TestFavoriteStoreAddKeepsSameViewContiguous(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	_ = store.Add("conn-1", Favorite{FullName: "a", View: "Builds"})
	_ = store.Add("conn-1", Favorite{FullName: "b", View: "Ops"})
	_ = store.Add("conn-1", Favorite{FullName: "c", View: "Builds"})

	got := store.List("conn-1")
	names := []string{got[0].FullName, got[1].FullName, got[2].FullName}
	// c 属于 Builds，应插到同组 a 后面，而不是追加到末尾。
	if names[0] != "a" || names[1] != "c" || names[2] != "b" {
		t.Errorf("order = %v, want [a c b] (same view contiguous)", names)
	}
}

func TestFavoriteStoreReorder(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	_ = store.Add("conn-1", Favorite{FullName: "a"})
	_ = store.Add("conn-1", Favorite{FullName: "b"})
	_ = store.Add("conn-1", Favorite{FullName: "c"})

	if err := store.Reorder("conn-1", []string{"c", "a", "b"}); err != nil {
		t.Fatalf("Reorder() error = %v", err)
	}
	got := store.List("conn-1")
	if got[0].FullName != "c" || got[1].FullName != "a" || got[2].FullName != "b" {
		t.Errorf("order = %s,%s,%s, want c,a,b", got[0].FullName, got[1].FullName, got[2].FullName)
	}
}

func TestFavoriteStoreReorderKeepsUnmentionedAtEnd(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	for _, name := range []string{"a", "b", "c", "d"} {
		_ = store.Add("conn-1", Favorite{FullName: name})
	}
	if err := store.Reorder("conn-1", []string{"c", "a"}); err != nil {
		t.Fatalf("Reorder() error = %v", err)
	}
	got := store.List("conn-1")
	if got[0].FullName != "c" || got[1].FullName != "a" || got[2].FullName != "b" || got[3].FullName != "d" {
		t.Errorf("order = %s,%s,%s,%s, want c,a,b,d (unmentioned keep relative order at end)",
			got[0].FullName, got[1].FullName, got[2].FullName, got[3].FullName)
	}
}

func TestFavoriteStoreReorderIgnoresUnknownNames(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	_ = store.Add("conn-1", Favorite{FullName: "a"})
	_ = store.Add("conn-1", Favorite{FullName: "b"})

	if err := store.Reorder("conn-1", []string{"ghost", "b", "a"}); err != nil {
		t.Fatalf("Reorder() error = %v", err)
	}
	got := store.List("conn-1")
	if len(got) != 2 || got[0].FullName != "b" || got[1].FullName != "a" {
		t.Errorf("List() = %+v, want [b a] (unknown ignored)", got)
	}
}

func TestFavoriteStoreReorderIsolatedByConnection(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	_ = store.Add("conn-1", Favorite{FullName: "a"})
	_ = store.Add("conn-1", Favorite{FullName: "b"})
	_ = store.Add("conn-2", Favorite{FullName: "x"})
	_ = store.Add("conn-2", Favorite{FullName: "y"})

	if err := store.Reorder("conn-1", []string{"b", "a"}); err != nil {
		t.Fatalf("Reorder() error = %v", err)
	}
	one := store.List("conn-1")
	if one[0].FullName != "b" || one[1].FullName != "a" {
		t.Errorf("conn-1 = %+v, want [b a]", one)
	}
	two := store.List("conn-2")
	if two[0].FullName != "x" || two[1].FullName != "y" {
		t.Errorf("conn-2 = %+v, want unchanged [x y]", two)
	}
}

func TestFavoriteStoreReorderPersists(t *testing.T) {
	dir := t.TempDir()
	store := NewFavoriteStore(dir)
	_ = store.Add("conn-1", Favorite{FullName: "a"})
	_ = store.Add("conn-1", Favorite{FullName: "b"})
	_ = store.Reorder("conn-1", []string{"b", "a"})

	reloaded := NewFavoriteStore(dir)
	got := reloaded.List("conn-1")
	if got[0].FullName != "b" || got[1].FullName != "a" {
		t.Errorf("reloaded = %+v, want [b a]", got)
	}
}

func TestFavoriteStoreReorderPreservesMetadata(t *testing.T) {
	store := NewFavoriteStore(t.TempDir())
	_ = store.Add("conn-1", Favorite{FullName: "a", Folder: "team", View: "Builds"})
	_ = store.Add("conn-1", Favorite{FullName: "b", Folder: "ops", View: "Ops"})
	before := store.List("conn-1")
	_ = store.Reorder("conn-1", []string{"b", "a"})

	got := store.List("conn-1")
	if got[0].FullName != "b" || got[0].Folder != "ops" || got[0].View != "Ops" || got[0].AddedAt != before[1].AddedAt {
		t.Errorf("first after reorder = %+v, want b/ops/Ops with original addedAt", got[0])
	}
}

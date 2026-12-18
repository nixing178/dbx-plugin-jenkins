package jenkins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Favorite 是一条任务收藏。FullName 是 Jenkins 任务的完整路径；
// Folder / View 记录收藏时所在的上下文，供收藏页点击后还原列表位置。
type Favorite struct {
	FullName string `json:"fullName"`
	Folder   string `json:"folder"`
	View     string `json:"view"`
	AddedAt  int64  `json:"addedAt"`
}

// favoritesData 是 favorites.json 的根结构：按连接 ID 分组。
type favoritesData map[string][]Favorite

// FavoriteStore 管理收藏的读写与持久化。所有操作由 mu 保护，
// 每次变更后整份原子写回磁盘，避免并发写坏文件。
type FavoriteStore struct {
	mu      sync.RWMutex
	dataDir string
	data    favoritesData
}

// FavoriteDataDir 返回收藏数据根目录：优先 DBX_PLUGIN_DATA_DIR，
// 回落 <UserCacheDir>/dbx-jenkins，与制品缓存共用同一插件数据根。
func FavoriteDataDir() string {
	base := strings.TrimSpace(os.Getenv("DBX_PLUGIN_DATA_DIR"))
	if base == "" {
		if dir, err := os.UserCacheDir(); err == nil {
			base = filepath.Join(dir, "dbx-jenkins")
		} else {
			base = os.TempDir()
		}
	}
	return base
}

// NewFavoriteStore 创建收藏仓库并从 dataDir/favorites.json 加载。
// 文件不存在或损坏时按空收藏处理，不阻塞插件启动。
func NewFavoriteStore(dataDir string) *FavoriteStore {
	store := &FavoriteStore{
		dataDir: dataDir,
		data:    make(favoritesData),
	}
	store.load()
	return store
}

func (s *FavoriteStore) load() {
	path := s.path()
	content, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var decoded favoritesData
	if err := json.Unmarshal(content, &decoded); err != nil {
		return
	}
	if decoded == nil {
		return
	}
	s.data = decoded
}

func (s *FavoriteStore) path() string {
	return filepath.Join(s.dataDir, "favorites.json")
}

// List 返回指定连接的收藏（副本），永不为 nil。
func (s *FavoriteStore) List(connectionID string) []Favorite {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := s.data[connectionID]
	out := make([]Favorite, len(items))
	copy(out, items)
	return out
}

// Add 收藏一个任务；同一连接下 fullName 重复时为幂等 no-op。
func (s *FavoriteStore) Add(connectionID string, favorite Favorite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if favorite.FullName == "" {
		return nil
	}
	for _, item := range s.data[connectionID] {
		if item.FullName == favorite.FullName {
			return nil
		}
	}
	favorite.AddedAt = time.Now().Unix()
	// 同一 view 的收藏必须连续存放：新项插到同组末尾，没有同组则追加到整份末尾。
	// 这样数组顺序就能同时表达「组顺序 + 组内顺序」，前端两级拖拽只需重排数组。
	items := s.data[connectionID]
	insertAt := len(items)
	for i, item := range items {
		if item.View == favorite.View {
			insertAt = i + 1
		}
	}
	items = append(items, Favorite{})
	copy(items[insertAt+1:], items[insertAt:])
	items[insertAt] = favorite
	s.data[connectionID] = items
	return s.persistLocked()
}

// Remove 取消收藏；不存在时幂等，不影响其它连接。
func (s *FavoriteStore) Remove(connectionID, fullName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := s.data[connectionID]
	kept := items[:0]
	for _, item := range items {
		if item.FullName != fullName {
			kept = append(kept, item)
		}
	}
	if len(kept) == 0 {
		delete(s.data, connectionID)
	} else {
		s.data[connectionID] = kept
	}
	return s.persistLocked()
}

// Reorder 按 fullNames 的顺序重排指定连接的收藏。
// 出现在 fullNames 里的项按给定顺序排在最前；未出现的项保持原相对顺序留在末尾；
// fullNames 里不存在的名字被忽略。全程只改顺序，不动 view / addedAt 等元数据。
func (s *FavoriteStore) Reorder(connectionID string, fullNames []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := s.data[connectionID]
	if len(items) == 0 {
		return nil
	}

	position := make(map[string]int, len(fullNames))
	for index, name := range fullNames {
		if _, exists := position[name]; !exists {
			position[name] = index
		}
	}

	// 稳定排序：先按 fullNames 里的下标；未列出的项统一排在末尾并保持原相对顺序。
	// 哨兵用 len(fullNames)+i，一定大于任何已列出的下标，又不会整数溢出。
	order := make(map[string]int, len(items))
	for i, item := range items {
		if index, ok := position[item.FullName]; ok {
			order[item.FullName] = index
		} else {
			order[item.FullName] = len(fullNames) + i
		}
	}
	reordered := make([]Favorite, len(items))
	copy(reordered, items)
	for i := 1; i < len(reordered); i++ {
		for j := i; j > 0 && order[reordered[j].FullName] < order[reordered[j-1].FullName]; j-- {
			reordered[j], reordered[j-1] = reordered[j-1], reordered[j]
		}
	}
	s.data[connectionID] = reordered
	return s.persistLocked()
}

// persistLocked 整份原子写回：先写临时文件再 rename，避免中途崩溃留下半截 JSON。
// 调用方必须持有 s.mu 写锁。
func (s *FavoriteStore) persistLocked() error {
	content, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return writeFavoritesFile(s.dataDir, content)
}

func writeFavoritesFile(dir string, content []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	target := filepath.Join(dir, "favorites.json")
	tmp, err := os.CreateTemp(dir, "favorites-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, target)
}

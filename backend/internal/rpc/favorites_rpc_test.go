package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nixing178/dbx-plugin-jenkins/internal/jenkins"
)

func newFavoritesService(t *testing.T) *Service {
	t.Helper()
	service := NewService()
	service.favorites = jenkins.NewFavoriteStore(t.TempDir())
	return service
}

func TestRPCFavoritesWithoutConnection(t *testing.T) {
	// 收藏是纯本地操作，未建立 Jenkins 连接也应可用。
	service := newFavoritesService(t)
	ctx := context.Background()

	result, rpcErr := service.Handle(ctx, "jenkins/favorites/list", json.RawMessage(`{"connectionId":"conn-1"}`))
	if rpcErr != nil {
		t.Fatalf("favorites/list error = %+v, want no error without connection", rpcErr)
	}
	decoded := decodeResult[struct {
		Favorites []struct {
			FullName string `json:"fullName"`
		} `json:"favorites"`
	}](t, result)
	if len(decoded.Favorites) != 0 {
		t.Errorf("favorites = %+v, want empty", decoded.Favorites)
	}
}

func TestRPCFavoritesAddListRemove(t *testing.T) {
	service := newFavoritesService(t)
	ctx := context.Background()

	add := func(payload string) {
		t.Helper()
		_, rpcErr := service.Handle(ctx, "jenkins/favorites/add", json.RawMessage(payload))
		if rpcErr != nil {
			t.Fatalf("favorites/add error = %+v", rpcErr)
		}
	}
	add(`{"connectionId":"conn-1","fullName":"team/demo","folder":"team","view":"Builds"}`)
	add(`{"connectionId":"conn-1","fullName":"deploy"}`)

	listed := decodeResult[struct {
		Favorites []struct {
			FullName string `json:"fullName"`
			Folder   string `json:"folder"`
			View     string `json:"view"`
			AddedAt  int64  `json:"addedAt"`
		} `json:"favorites"`
	}](t, mustHandle(t, service, "jenkins/favorites/list", `{"connectionId":"conn-1"}`))
	if len(listed.Favorites) != 2 {
		t.Fatalf("favorites = %+v, want 2", listed.Favorites)
	}
	if listed.Favorites[0].FullName != "team/demo" || listed.Favorites[0].Folder != "team" || listed.Favorites[0].View != "Builds" {
		t.Errorf("first = %+v, want team/demo@team/Builds", listed.Favorites[0])
	}
	if listed.Favorites[0].AddedAt <= 0 {
		t.Errorf("AddedAt = %d, want positive", listed.Favorites[0].AddedAt)
	}

	_, rpcErr := service.Handle(ctx, "jenkins/favorites/remove", json.RawMessage(`{"connectionId":"conn-1","fullName":"team/demo"}`))
	if rpcErr != nil {
		t.Fatalf("favorites/remove error = %+v", rpcErr)
	}
	after := decodeResult[struct {
		Favorites []struct {
			FullName string `json:"fullName"`
		} `json:"favorites"`
	}](t, mustHandle(t, service, "jenkins/favorites/list", `{"connectionId":"conn-1"}`))
	if len(after.Favorites) != 1 || after.Favorites[0].FullName != "deploy" {
		t.Errorf("after remove = %+v, want [deploy]", after.Favorites)
	}
}

func TestRPCFavoritesIsolatedByConnection(t *testing.T) {
	service := newFavoritesService(t)
	ctx := context.Background()
	_, _ = service.Handle(ctx, "jenkins/favorites/add", json.RawMessage(`{"connectionId":"conn-a","fullName":"a-job"}`))
	_, _ = service.Handle(ctx, "jenkins/favorites/add", json.RawMessage(`{"connectionId":"conn-b","fullName":"b-job"}`))

	for conn, want := range map[string]string{"conn-a": "a-job", "conn-b": "b-job", "conn-c": ""} {
		listed := decodeResult[struct {
			Favorites []struct {
				FullName string `json:"fullName"`
			} `json:"favorites"`
		}](t, mustHandle(t, service, "jenkins/favorites/list", `{"connectionId":"`+conn+`"}`))
		if want == "" {
			if len(listed.Favorites) != 0 {
				t.Errorf("%s = %+v, want empty", conn, listed.Favorites)
			}
		} else if len(listed.Favorites) != 1 || listed.Favorites[0].FullName != want {
			t.Errorf("%s = %+v, want [%s]", conn, listed.Favorites, want)
		}
	}
}

func TestRPCFavoritesAddRequiresFullName(t *testing.T) {
	service := newFavoritesService(t)
	_, rpcErr := service.Handle(
		context.Background(),
		"jenkins/favorites/add",
		json.RawMessage(`{"connectionId":"conn-1"}`),
	)
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("favorites/add error = %+v, want invalid params (-32602)", rpcErr)
	}
}

func TestRPCFavoritesRemoveRequiresFullName(t *testing.T) {
	service := newFavoritesService(t)
	_, rpcErr := service.Handle(
		context.Background(),
		"jenkins/favorites/remove",
		json.RawMessage(`{"connectionId":"conn-1"}`),
	)
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("favorites/remove error = %+v, want invalid params (-32602)", rpcErr)
	}
}

func TestRPCFavoritesReorder(t *testing.T) {
	service := newFavoritesService(t)
	ctx := context.Background()
	for _, name := range []string{"a", "b", "c"} {
		_, _ = service.Handle(ctx, "jenkins/favorites/add", json.RawMessage(`{"connectionId":"conn-1","fullName":"`+name+`"}`))
	}

	_, rpcErr := service.Handle(ctx, "jenkins/favorites/reorder", json.RawMessage(`{"connectionId":"conn-1","fullNames":["c","a","b"]}`))
	if rpcErr != nil {
		t.Fatalf("favorites/reorder error = %+v", rpcErr)
	}
	listed := decodeResult[struct {
		Favorites []struct {
			FullName string `json:"fullName"`
		} `json:"favorites"`
	}](t, mustHandle(t, service, "jenkins/favorites/list", `{"connectionId":"conn-1"}`))
	if len(listed.Favorites) != 3 || listed.Favorites[0].FullName != "c" || listed.Favorites[1].FullName != "a" || listed.Favorites[2].FullName != "b" {
		t.Errorf("after reorder = %+v, want [c a b]", listed.Favorites)
	}
}

func TestRPCFavoritesReorderMissingConnectionID(t *testing.T) {
	service := newFavoritesService(t)
	_, rpcErr := service.Handle(
		context.Background(),
		"jenkins/favorites/reorder",
		json.RawMessage(`{"fullNames":["a"]}`),
	)
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Fatalf("favorites/reorder error = %+v, want invalid params (-32602)", rpcErr)
	}
}

func TestRPCFavoritesReorderWithoutConnection(t *testing.T) {
	// reorder 与 add/list 一样是纯本地操作，未连接 Jenkins 也应可用。
	service := newFavoritesService(t)
	_, rpcErr := service.Handle(
		context.Background(),
		"jenkins/favorites/reorder",
		json.RawMessage(`{"connectionId":"conn-1","fullNames":["a"]}`),
	)
	if rpcErr != nil {
		t.Fatalf("favorites/reorder error = %+v, want no error without connection", rpcErr)
	}
}

func mustHandle(t *testing.T, service *Service, method, payload string) any {
	t.Helper()
	result, rpcErr := service.Handle(context.Background(), method, json.RawMessage(payload))
	if rpcErr != nil {
		t.Fatalf("%s error = %+v", method, rpcErr)
	}
	return result
}

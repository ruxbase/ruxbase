// Regression tests: a public sign-up can't take an id under which data of an
// earlier account is still stored.

package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/types"
)

func TestSignUpCannotReuseOwnerOfData(t *testing.T) {
	n := rtNodes(t, 1, false)[0]

	users, err := n.app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	open := ""
	users.CreateRule = &open
	if err := n.app.Save(users); err != nil {
		t.Fatal(err)
	}

	signUp := func(id, email string) int {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"id": id, "email": email,
			"password": "Password123456!", "passwordConfirm": "Password123456!",
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.Post(n.url+"/api/collections/users/records", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}

	storage := core.NewStorageManager(n.app)
	if _, err := storage.CreateBucket(&core.StorageBucket{Name: "private"}); err != nil {
		t.Fatal(err)
	}

	stores := []struct {
		name string
		keep func(ownerId string) error
	}{
		{"knowledge", func(ownerId string) error {
			_, err := core.IndexKnowledgeChunk(context.Background(), n.app, &core.KnowledgeChunk{OwnerId: ownerId, Title: "t", Content: "note"})
			return err
		}},
		{"agent", func(ownerId string) error {
			_, err := core.RegisterAgent(context.Background(), n.app, &core.AgentIdentity{Name: "owned", OwnerId: ownerId})
			return err
		}},
		{"storage_object", func(ownerId string) error {
			_, err := storage.UploadObject(context.Background(), "private", "note.txt", ownerId, "text/plain", []byte("note"), nil)
			return err
		}},
		{"storage_upload", func(ownerId string) error {
			_, err := storage.StartMultipartUpload("private", "part.bin", ownerId)
			return err
		}},
	}

	for i, store := range stores {
		t.Run(store.name, func(t *testing.T) {
			id := "owneraccount00" + string(rune('0'+i))
			if code := signUp(id, store.name+"-first@example.com"); code != http.StatusOK {
				t.Fatalf("first sign-up status %d", code)
			}
			if err := store.keep(id); err != nil {
				t.Fatal(err)
			}
			first, err := n.app.FindRecordById("users", id)
			if err != nil {
				t.Fatal(err)
			}
			if err := n.app.Delete(first); err != nil {
				t.Fatal(err)
			}
			if code := signUp(id, store.name+"-second@example.com"); code != http.StatusBadRequest {
				t.Fatalf("expected 400 for the reused id, got %d", code)
			}
		})
	}

	t.Run("batch create", func(t *testing.T) {
		n.app.Settings().Batch.Enabled = true
		n.app.Settings().Batch.MaxRequests = 5
		body := `{"requests":[{"method":"POST","url":"/api/collections/users/records","body":{"id":"owneraccount000","email":"batch@example.com","password":"Password123456!","passwordConfirm":"Password123456!"}}]}`
		res, err := http.Post(n.url+"/api/batch", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(out), "validation_not_unique") {
			t.Fatalf("expected the reused id to be refused, got %d %s", res.StatusCode, out)
		}
	})

	t.Run("unreferenced id stays available", func(t *testing.T) {
		if code := signUp("freeaccount0001", "free@example.com"); code != http.StatusOK {
			t.Fatalf("sign-up status %d", code)
		}
	})
}

func TestOwnerDataIsIndexedByOwner(t *testing.T) {
	n := rtNodes(t, 1, false)[0]

	for _, table := range []string{"_ai_agents", "_ai_knowledge_chunks", "_storage_objects", "_storage_uploads"} {
		var indexed bool
		err := n.app.DB().NewQuery(`
			SELECT EXISTS (
				SELECT 1 FROM pg_index i
				JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
				WHERE i.indrelid = to_regclass({:table}) AND a.attname = 'owner_id'
			)
		`).Bind(dbx.Params{"table": table}).Row(&indexed)
		if err != nil {
			t.Fatal(err)
		}
		if !indexed {
			t.Errorf("%s has no index that starts with owner_id", table)
		}
	}
}

func TestOwnerCheckOutageIsServiceUnavailable(t *testing.T) {
	const records = "/api/collections/users/records"
	const body = `{"id":"outageowner0001","email":"outage-owner@example.com","password":"Password123456!","passwordConfirm":"Password123456!"}`

	newOpenApp := func(t *testing.T) *proxiedApp {
		t.Helper()
		p := newProxiedApp(t)
		users, err := p.app.FindCollectionByNameOrId("users")
		if err != nil {
			t.Fatal(err)
		}
		users.CreateRule = types.Pointer("")
		if err := p.app.Save(users); err != nil {
			t.Fatal(err)
		}
		p.app.Settings().Logs.MaxDays = 0
		return p
	}

	t.Run("database unreachable", func(t *testing.T) {
		p := newOpenApp(t)
		p.proxy.Cut()
		p.expect(t, "sign-up", "POST", records, "", body, http.StatusServiceUnavailable)
	})

	t.Run("lost during the owner check", func(t *testing.T) {
		p := newOpenApp(t)
		p.proxy.DropOnReply("owner_data")
		p.expect(t, "sign-up", "POST", records, "", body, http.StatusServiceUnavailable)
		if !p.proxy.Dropped() {
			t.Error("the connection was not dropped")
		}
	})
}

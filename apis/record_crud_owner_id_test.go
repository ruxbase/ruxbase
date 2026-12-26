// Regression tests: a public sign-up can't take an id under which data of an
// earlier account is still stored.

package apis_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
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

	t.Run("unreferenced id stays available", func(t *testing.T) {
		if code := signUp("freeaccount0001", "free@example.com"); code != http.StatusOK {
			t.Fatalf("sign-up status %d", code)
		}
	})
}

package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/security"
)

type deployGuidance struct {
	SecurityChecklist []string          `json:"securityChecklist"`
	RecommendedEnv    map[string]string `json:"recommendedEnv"`
}

func buildRuxbase(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "ruxbase")
	if out, err := exec.Command("go", "build", "-o", bin, "../../examples/base").CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

func readDeployGuidance(t *testing.T, bin string) deployGuidance {
	t.Helper()
	out, err := exec.Command(bin, "deploy", "--json", "--dir", t.TempDir()).Output()
	if err != nil {
		t.Fatalf("deploy --json failed: %v", err)
	}
	var guidance deployGuidance
	if err := json.Unmarshal(out, &guidance); err != nil {
		t.Fatalf("invalid deploy output: %v", err)
	}
	return guidance
}

// goSources returns the non-test Go sources, without cmd/deploy.go.
func goSources(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			path == filepath.Join(root, "cmd", "deploy.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		all.Write(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all.String()
}

// The variables printed by "ruxbase deploy" must have an effect, and the
// documented encryption flag must store the settings encrypted.
func TestCLI_DeployGuidanceIsEffective(t *testing.T) {
	bin := buildRuxbase(t)
	guidance := readDeployGuidance(t, bin)

	const keyEnv = "RUXBASE_ENCRYPTION_KEY"
	const flag = "--encryptionEnv=" + keyEnv
	if !strings.Contains(strings.Join(guidance.SecurityChecklist, "\n"), flag) {
		t.Fatalf("the checklist does not name %s", flag)
	}

	sources := goSources(t)
	for name := range guidance.RecommendedEnv {
		// the key variable has no built-in name, it is read through the flag
		if name != keyEnv && !strings.Contains(sources, `"`+name+`"`) {
			t.Errorf("printed variable %s is not read by any code", name)
		}
	}

	database, err := tests.NewTestDatabase()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tests.DropTestDatabase(database.Name); err != nil {
			t.Error(err)
		}
	})

	dataDir := t.TempDir()
	run := func(key string) ([]byte, error) {
		command := exec.Command(bin, "superuser", "upsert", "deploy@example.com", "correct-horse-battery", "--dir", dataDir, flag)
		command.Env = append(os.Environ(), "DATABASE_URL="+database.URL, keyEnv+"="+key)
		return command.CombinedOutput()
	}

	key := strings.Repeat("k", 32) // test value
	if out, err := run(key); err != nil {
		t.Fatalf("first run failed: %v\n%s", err, out)
	}

	db, err := dbx.Open("pgx", database.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var stored string
	if err := db.NewQuery("SELECT value::text FROM _params WHERE id = 'settings'").Row(&stored); err != nil {
		t.Fatal(err)
	}
	checkEncryptedSettings(t, stored, key)

	if out, err := run(key); err != nil {
		t.Fatalf("restart with the same key failed: %v\n%s", err, out)
	}
	if _, err := run(strings.Repeat("w", 32)); err == nil {
		t.Fatal("expected a failure with a wrong encryption key")
	}
}

// The clean machine test reads its commands from the single VPS guide.
func TestCLI_SingleVPSGuideBlocks(t *testing.T) {
	script := filepath.Join("..", "..", "scripts", "test-single-vps.sh")
	if out, err := exec.Command("bash", script, "--check").CombinedOutput(); err != nil {
		t.Fatalf("the guide and the script differ: %v\n%s", err, out)
	}
}

// checkEncryptedSettings verifies that the stored settings are a ciphertext of
// the key. The failures don't print the value.
func checkEncryptedSettings(t *testing.T, stored, key string) {
	t.Helper()

	var object map[string]any
	if json.Unmarshal([]byte(stored), &object) == nil {
		t.Fatalf("the stored settings are a plain JSON object (length %d)", len(stored))
	}

	decrypted, err := security.Decrypt(stored, key)
	if err != nil {
		t.Fatalf("the stored settings can't be decrypted with the key (length %d): %v", len(stored), err)
	}

	var settings map[string]any
	if err := json.Unmarshal(decrypted, &settings); err != nil {
		t.Fatalf("the decrypted settings aren't a JSON object (length %d)", len(decrypted))
	}
	if _, ok := settings["smtp"]; !ok {
		t.Fatalf("the decrypted settings have no smtp entry (length %d)", len(decrypted))
	}
}

package core_test

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/AbdullahZaher/ruxbase/tests"
	"github.com/AbdullahZaher/ruxbase/tools/logger"
)

func TestFailedLogBatchPrintsErrorEntries(t *testing.T) {
	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	defer app.Cleanup()
	app.Settings().Logs.MaxDays = 1
	app.Settings().Logs.MinLevel = 0

	handler, ok := app.Logger().Handler().(*logger.BatchHandler)
	if !ok {
		t.Fatalf("unexpected handler %T", app.Logger().Handler())
	}
	flush := context.WithValue(context.Background(), logger.BlockKey, true)
	if err := handler.WriteAll(flush); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AuxDB().NewQuery("DROP TABLE _logs").Execute(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)

	// built from parts so that the secret scan does not take it for a real token
	const jwt = "eyJhbGciOiJIUzI1NiJ9" + ".eyJpZCI6InNlY3JldCJ9" + ".c2lnbmF0dXJl"
	app.Logger().Info("harmless info entry")
	app.Logger().Error("payment failed",
		slog.String("error", `Get "https://example.com/hook?key=query-secret": token `+jwt+` rx_svc_abcdefgh_keysecret postgres://u:dsn-secret@db/x`),
		slog.Any("body", "body-secret"),
	)
	app.Logger().Error("upstream rejected",
		slog.String("error", "Authorization: Basic "+"header-secret\nCookie: session=cookie-secret\nSignature=sign-secret"),
	)
	app.Logger().Error("POST /api/collections/a/records?token=url-secret x",
		slog.String("type", "request"),
		slog.String("url", "/api/collections/a/records?token=url-secret"),
	)
	for range 100 {
		app.Logger().Error("repeated", slog.String("error", strings.Repeat("x", 5000)))
	}
	if err := handler.WriteAll(flush); err != nil {
		t.Fatal(err)
	}

	printed := out.String()
	for _, expected := range []string{"payment failed", "POST /api/collections/a/records", "omitted"} {
		if !strings.Contains(printed, expected) {
			t.Errorf("expected %q in the output", expected)
		}
	}
	for _, secret := range []string{"query-secret", "url-secret", "body-secret", "dsn-secret", "keysecret", "header-secret", "cookie-secret", "sign-secret", jwt, "harmless info entry"} {
		if strings.Contains(printed, secret) {
			t.Errorf("unexpected %q in the output", secret)
		}
	}
	if len(printed) > 40_000 {
		t.Errorf("unbounded output of %d bytes", len(printed))
	}
}

func TestFailedLogBatchHidesQuotedPasswordsAndURLPaths(t *testing.T) {
	// every value that must disappear contains "LEAK"
	texts := []string{
		`password="my LEAK pass"`,
		`{"password":"my \"LEAK\" pass"}`,
		`connect failed: host=h password='my LEAK pass' dbname=d`,
		`password="unterminated LEAK pass`,
		`pwd=LEAK`,
		`dial postgres://user:pa/ss-LEAK@host/db: refused`,
		`Post "https://hooks.example.com/services/T0/B0/LEAK": EOF`,
		`GET https://user:LEAK@h.example.com failed`,
	}
	printed := printedFallbackErrors(t, texts)

	for _, line := range printed {
		if strings.Contains(line, "LEAK") {
			t.Errorf("unexpected secret in %s", line)
		}
	}
	if all := strings.Join(printed, "\n"); !strings.Contains(all, "https://hooks.example.com") {
		t.Errorf("expected the host to be kept in %s", all)
	}
}

// printedFallbackErrors logs the error texts while the log table is missing and
// returns the lines printed instead.
func printedFallbackErrors(t *testing.T, texts []string) []string {
	t.Helper()

	app, err := tests.NewTestApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Cleanup)
	app.Settings().Logs.MaxDays = 1
	app.Settings().Logs.MinLevel = 0

	handler, ok := app.Logger().Handler().(*logger.BatchHandler)
	if !ok {
		t.Fatalf("unexpected handler %T", app.Logger().Handler())
	}
	flush := context.WithValue(context.Background(), logger.BlockKey, true)
	if err := handler.WriteAll(flush); err != nil {
		t.Fatal(err)
	}
	if _, err := app.AuxDB().NewQuery("DROP TABLE _logs").Execute(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)

	for _, text := range texts {
		app.Logger().Error("failed", slog.String("error", text))
	}
	if err := handler.WriteAll(flush); err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSpace(out.String()), "\n")
}

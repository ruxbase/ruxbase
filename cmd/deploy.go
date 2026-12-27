package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

// DeployGuidance describes recommended production deployment practices.
type DeployGuidance struct {
	PlatformRequirements []string          `json:"platformRequirements"`
	SecurityChecklist    []string          `json:"securityChecklist"`
	DatabaseRoles        map[string]string `json:"databaseRoles"`
	RecommendedEnv       map[string]string `json:"recommendedEnv"`
}

// NewDeployCommand returns a command displaying production deployment guidance,
// security preflight advice, and architectural configuration rules.
func NewDeployCommand(app core.App) *cobra.Command {
	var jsonOutput bool

	command := &cobra.Command{
		Use:          "deploy",
		Short:        "Display production deployment guidelines, security preflight, and role separation rules",
		SilenceUsage: true,
		RunE: func(command *cobra.Command, args []string) error {
			guidance := DeployGuidance{
				PlatformRequirements: []string{
					"External PostgreSQL 17 or 18 instance with SSL enabled (dev embedded Postgres is for local dev only)",
					"pgvector extension enabled for semantic search and embedding vectors",
					"Linux AMD64 or ARM64 container runtime with non-root execution user (UID 10001)",
					"Reverse proxy (Nginx, Caddy, Traefik, or AWS ALB) terminating TLS with HTTP/2 or HTTP/3",
				},
				SecurityChecklist: []string{
					"Set --dev=false in all production environments",
					"Set RUXBASE_ENCRYPTION_KEY to exactly 32 characters and pass --encryptionEnv=RUXBASE_ENCRYPTION_KEY to every command (without the flag the settings are stored unencrypted)",
					"Never connect the runtime as superuser 'postgres' (use a non-superuser 'ruxbase_app' role)",
					"Terminate TLS in a reverse proxy and keep the application port on loopback",
					"Copy backups to off-host storage and keep the encryption key separately from them",
				},
				DatabaseRoles: map[string]string{
					"ruxbase_app":            "Runtime identity of 'serve': owns the Ruxbase database and applies the migrations on start; no SUPERUSER, BYPASSRLS, CREATEDB or CREATEROLE",
					"database administrator": "Creates the role, the database, the vector and pgcrypto extensions and the RLS roles once",
				},
				RecommendedEnv: map[string]string{
					"DATABASE_URL":           "postgres://ruxbase_app:***@postgres-host:5432/ruxbase?sslmode=verify-full",
					"RUXBASE_ENCRYPTION_KEY": "<32 characters, eg. openssl rand -hex 16>",
					"RUXBASE_DB_MAX_CONNS":   "20",
				},
			}

			if jsonOutput {
				bytes, _ := json.MarshalIndent(guidance, "", "  ")
				fmt.Println(string(bytes))
				return nil
			}

			fmt.Println(color.CyanString("Ruxbase Production Deployment & Architecture Guidance"))
			fmt.Println(strings.Repeat("=", 60))

			fmt.Println(color.YellowString("\n1. Platform & Infrastructure Requirements:"))
			for _, req := range guidance.PlatformRequirements {
				fmt.Printf("  • %s\n", req)
			}

			fmt.Println(color.YellowString("\n2. Mandatory Security Checklist:"))
			for _, sec := range guidance.SecurityChecklist {
				fmt.Printf("  • %s\n", sec)
			}

			fmt.Println(color.YellowString("\n3. Least-Privilege Database Role Separation:"))
			for role, desc := range guidance.DatabaseRoles {
				fmt.Printf("  • %s: %s\n", color.GreenString(role), desc)
			}

			fmt.Println(color.YellowString("\n4. Recommended Runtime Environment Variables:"))
			for k, v := range guidance.RecommendedEnv {
				fmt.Printf("  • %s=%s\n", k, v)
			}

			fmt.Println(strings.Repeat("=", 60))
			return nil
		},
	}

	command.Flags().BoolVar(&jsonOutput, "json", false, "output deployment guidance as machine-readable JSON")
	return command
}

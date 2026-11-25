package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/admin"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/cli"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/store"
)

// Bootstrap environment variables. They are read here only, never kept in
// config.Config, so the password does not travel through the program.
const (
	envAdminUser     = "TICKTRACE_ADMIN_USER"
	envAdminPassword = "TICKTRACE_ADMIN_PASSWORD"
	envAdminPWFile   = "TICKTRACE_ADMIN_PASSWORD_FILE"
	envAllowWeak     = "TICKTRACE_ALLOW_WEAK_BOOTSTRAP"
)

// maxPasswordFile bounds what is read from TICKTRACE_ADMIN_PASSWORD_FILE.
const maxPasswordFile = 4096

type bootstrapStore interface {
	CountAdminUsers(ctx context.Context) (int, error)
	BootstrapAdminUser(ctx context.Context, username, phc string, nowNs int64) (int64, bool, error)
	InsertAudit(ctx context.Context, r store.AuditRow) error
	Setting(ctx context.Context, key string) (string, bool, error)
}

// bootstrapAdmin creates the first admin account from the environment, and
// only while admin_user is empty:
//
//   - TICKTRACE_ADMIN_USER plus TICKTRACE_ADMIN_PASSWORD or
//     TICKTRACE_ADMIN_PASSWORD_FILE (one trailing newline is dropped); the
//     account must change its password at the first login;
//   - the password must meet the password policy, unless
//     TICKTRACE_ALLOW_WEAK_BOOTSTRAP=1 (a development switch, warned about
//     at every start, never for production);
//   - once an account exists the variables are ignored (the file is not
//     even read) and a warning asks to remove them;
//   - several instances starting at once create one account
//     (store.BootstrapAdminUser serialises on an advisory lock).
//
// A configuration error is returned and stops the service.
func bootstrapAdmin(ctx context.Context, log *slog.Logger, st bootstrapStore, hasher *auth.Hasher,
	getenv func(string) string, readFile func(string) ([]byte, error), stat func(string) (fs.FileInfo, error), now func() time.Time) error {
	weak := false
	switch v := getenv(envAllowWeak); v {
	case "", "0":
	case "1":
		weak = true
		log.Warn(envAllowWeak + "=1: a bootstrap password that fails the password policy is accepted. " +
			"This is a development switch: never use it in production")
	default:
		return fmt.Errorf("%s must be 0 or 1", envAllowWeak)
	}
	user, pw, pwFile := getenv(envAdminUser), getenv(envAdminPassword), getenv(envAdminPWFile)
	if pw != "" && pwFile != "" {
		return fmt.Errorf("set %s or %s, not both", envAdminPassword, envAdminPWFile)
	}
	n, err := st.CountAdminUsers(ctx)
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if n > 0 {
		if pw != "" || pwFile != "" || user != "" {
			log.Warn("an admin account exists: " + envAdminUser + ", " + envAdminPassword + " and " + envAdminPWFile +
				" are ignored and should be removed from the environment")
		}
		return nil
	}
	if user == "" && pw == "" && pwFile == "" {
		log.Warn("no admin account exists: set " + envAdminUser + " and " + envAdminPWFile + " (or " + envAdminPassword +
			") to create the first one at the next start")
		return nil
	}
	if user == "" || (pw == "" && pwFile == "") {
		return fmt.Errorf("the first admin needs %s and %s (or %s)", envAdminUser, envAdminPWFile, envAdminPassword)
	}
	if err := auth.ValidateUsername(user); err != nil {
		return fmt.Errorf("%s: %w", envAdminUser, err)
	}
	if pwFile != "" {
		// Docker and Kubernetes secrets under /run/secrets are mounted
		// readable by design and isolated per container.
		if !strings.HasPrefix(filepath.Clean(pwFile), "/run/secrets/") {
			if fi, err := stat(pwFile); err == nil && fi.Mode().Perm()&0o004 != 0 {
				log.Warn(envAdminPWFile + " is readable by every user on the host; restrict it (chmod o-r) or use a container secret")
			}
		}
		b, err := readFile(pwFile)
		if err != nil {
			return fmt.Errorf("%s: cannot read the file", envAdminPWFile)
		}
		if len(b) > maxPasswordFile {
			return fmt.Errorf("%s: the file is too large", envAdminPWFile)
		}
		if pw, err = cli.ReadPasswordLine(bytes.NewReader(b)); err != nil {
			return fmt.Errorf("%s: %w", envAdminPWFile, err)
		}
	}
	title := dashcfg.Defaults[dashcfg.KeySiteTitle]
	if v, ok, err := st.Setting(ctx, dashcfg.KeySiteTitle); err == nil && ok && v != "" {
		title = v
	}
	reason := "first admin from the environment"
	if err := auth.CheckPassword(pw, auth.PolicyContext{Username: user, SiteTitle: title}); err != nil {
		var pe *auth.PolicyError
		why := "rejected"
		if errors.As(err, &pe) {
			why = pe.Reason()
		}
		if !weak {
			return fmt.Errorf("the bootstrap admin password does not meet the password policy (%s); "+
				"choose a stronger one, or set %s=1 for development only", why, envAllowWeak)
		}
		log.Warn("the bootstrap admin password does not meet the password policy; accepted because of "+envAllowWeak+
			"=1. It must be changed at the first login", "reason", why)
		reason += " (weak password allowed by " + envAllowWeak + ")"
	}
	phc, err := hasher.Hash(ctx, pw)
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	id, created, err := st.BootstrapAdminUser(ctx, user, phc, now().UnixNano())
	if err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	if !created {
		log.Info("bootstrap: another instance created the first admin account")
		return nil
	}
	log.Info("bootstrap: first admin account created; its password must be changed at the first login", "user", user)
	// The account exists now; a failed audit write is logged (WriteAudit
	// logs the event line first) but does not stop the service.
	_ = admin.WriteAudit(ctx, st, log, store.AuditRow{
		TimeNs: now().UnixNano(), ActorID: id, ActorName: admin.ActionBootstrap, Action: admin.ActionBootstrap,
		Object: admin.UserObject(user), Result: "success", Reason: reason,
		Diff: map[string]any{"must_change": map[string]any{"from": nil, "to": true}},
	})
	return nil
}

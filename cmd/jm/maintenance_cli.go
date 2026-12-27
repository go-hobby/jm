package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/backupcrypto"
)

func runDecryptAuditValue() error {
	const maxValueBytes = 4 << 20
	value, err := io.ReadAll(io.LimitReader(os.Stdin, maxValueBytes+1))
	if err != nil {
		return err
	}
	if len(value) > maxValueBytes {
		return fmt.Errorf("encrypted audit value exceeds %d bytes", maxValueBytes)
	}
	keyTexts := []string{strings.TrimSpace(os.Getenv("JM_AUDIT_ENCRYPTION_KEY"))}
	for _, keyText := range strings.Split(os.Getenv("JM_AUDIT_ENCRYPTION_OLD_KEYS"), ",") {
		keyTexts = append(keyTexts, strings.TrimSpace(keyText))
	}
	plain, err := audit.DecryptAuditValueWithKeyRing(keyTexts, strings.TrimSpace(string(value)))
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, plain)
	return err
}

func runBackupEncrypt(opts options) error {
	masterKey, err := backupcrypto.LoadMasterKey(opts.backupKeyFile)
	if err != nil {
		return fmt.Errorf("load backup master key: %w", err)
	}
	src, closeSrc, err := openBackupInput(opts.input)
	if err != nil {
		return err
	}
	defer closeSrc()
	dst, closeDst, err := openBackupOutput(opts.output)
	if err != nil {
		return err
	}
	if err := backupcrypto.Encrypt(dst, src, masterKey); err != nil {
		_ = closeDst()
		return err
	}
	return closeDst()
}

func runBackupDecrypt(opts options) error {
	masterKeys := make([][]byte, 0, 4)
	for _, path := range append([]string{opts.backupKeyFile}, strings.Split(opts.backupOldKeys, ",")...) {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		key, err := backupcrypto.LoadMasterKey(path)
		if err != nil {
			return fmt.Errorf("load backup master key %s: %w", path, err)
		}
		masterKeys = append(masterKeys, key)
	}
	if len(masterKeys) == 0 {
		return errors.New("at least one backup master key is required")
	}
	src, closeSrc, err := openBackupInput(opts.input)
	if err != nil {
		return err
	}
	defer closeSrc()
	dst, closeDst, err := openBackupOutput(opts.output)
	if err != nil {
		return err
	}
	if err := backupcrypto.Decrypt(dst, src, masterKeys); err != nil {
		_ = closeDst()
		return err
	}
	return closeDst()
}

func openBackupInput(path string) (io.Reader, func() error, error) {
	if path == "-" {
		return os.Stdin, func() error { return nil }, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	return file, file.Close, nil
}

func openBackupOutput(path string) (io.Writer, func() error, error) {
	if path == "-" {
		return os.Stdout, func() error { return nil }, nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	return file, func() error {
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return err
		}
		return file.Close()
	}, nil
}

func runAuditKeyRotation() error {
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	dsn := strings.TrimSpace(os.Getenv("JM_SQL_AUDIT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("JM_DATASAFE_DSN"))
	}
	if dsn == "" {
		return errors.New("JM_SQL_AUDIT_DSN or JM_DATASAFE_DSN is required for audit key rotation")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	stats, err := audit.RotateAuditEncryption(
		ctx, dsn, envDefault("JM_AUDIT_SPOOL_DIR", "/tmp/jm-audit-spool"),
	)
	if err != nil {
		return fmt.Errorf("rotate audit encryption: %w", err)
	}
	log.Printf("audit key rotation complete: sql_rows=%d encryption_rows=%d spool_files=%d",
		stats.SQLRecords, stats.EncryptionRecords, stats.SpoolFiles)
	return nil
}

func runMigrateAuditSchema() error {
	if err := applyDataSafeDSN(); err != nil {
		return err
	}
	dsn := strings.TrimSpace(os.Getenv("JM_SQL_AUDIT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("JM_DATASAFE_DSN"))
	}
	if dsn == "" {
		return errors.New("JM_SQL_AUDIT_DSN or JM_DATASAFE_DSN is required for audit schema migration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := audit.MigrateAuditSchema(ctx, dsn); err != nil {
		return fmt.Errorf("migrate audit schema: %w", err)
	}
	log.Printf("audit schema migration complete")
	return nil
}

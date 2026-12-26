package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-hobby/jm/internal/backupcrypto"
)

func migrationBackupSealingEnabled() bool {
	enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv("JM_SEAL_MIGRATION_BACKUPS")))
	return err == nil && enabled
}

func sealMigrationBackup(path string) (string, error) {
	if !migrationBackupSealingEnabled() {
		return path, nil
	}
	keyFile := envDefault("JM_BACKUP_KEY_FILE", "/etc/jm/backup.key")
	return sealMigrationBackupWithKey(path, keyFile)
}

func sealMigrationBackupWithKey(path, keyFile string) (string, error) {
	masterKey, err := backupcrypto.LoadMasterKey(keyFile)
	if err != nil {
		return "", fmt.Errorf("load backup master key: %w", err)
	}
	source, err := os.Open(path)
	if err != nil {
		return "", err
	}
	tempPath := fmt.Sprintf("%s.jmenc.tmp-%d", path, os.Getpid())
	output, err := os.OpenFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = source.Close()
		return "", err
	}
	encryptErr := backupcrypto.Encrypt(output, source, masterKey)
	closeSourceErr := source.Close()
	if encryptErr == nil {
		encryptErr = closeSourceErr
	}
	if encryptErr == nil {
		encryptErr = output.Sync()
	}
	closeOutputErr := output.Close()
	if encryptErr == nil {
		encryptErr = closeOutputErr
	}
	if encryptErr != nil {
		_ = os.Remove(tempPath)
		return "", encryptErr
	}
	encryptedPath := path + ".jmenc"
	if err := os.Rename(tempPath, encryptedPath); err != nil {
		_ = os.Remove(tempPath)
		return "", err
	}
	checksum, err := fileSHA256(encryptedPath)
	if err != nil {
		return "", err
	}
	checksumPath := encryptedPath + ".sha256"
	checksumTemp := fmt.Sprintf("%s.tmp-%d", checksumPath, os.Getpid())
	line := hex.EncodeToString(checksum[:]) + "  " + filepath.Base(encryptedPath) + "\n"
	if err := os.WriteFile(checksumTemp, []byte(line), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(checksumTemp, checksumPath); err != nil {
		_ = os.Remove(checksumTemp)
		return "", err
	}
	if err := scrubAndRemove(path); err != nil {
		return "", fmt.Errorf("remove plaintext migration backup: %w", err)
	}
	return encryptedPath, nil
}

func materializeMigrationBackup(path string) (string, func(), error) {
	if !strings.HasSuffix(path, ".jmenc") {
		return path, func() {}, nil
	}
	keyFile := envDefault("JM_BACKUP_KEY_FILE", "/etc/jm/backup.key")
	return materializeMigrationBackupWithKeys(path, keyFile, os.Getenv("JM_BACKUP_OLD_KEY_FILES"))
}

func materializeMigrationBackupWithKeys(path, keyFile, oldKeyFiles string) (string, func(), error) {
	masterKeys := make([][]byte, 0, 4)
	for _, candidate := range append([]string{keyFile}, strings.Split(oldKeyFiles, ",")...) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		key, err := backupcrypto.LoadMasterKey(candidate)
		if err != nil {
			return "", nil, fmt.Errorf("load backup master key %s: %w", candidate, err)
		}
		masterKeys = append(masterKeys, key)
	}
	source, err := os.Open(path)
	if err != nil {
		return "", nil, err
	}
	defer source.Close()
	plaintext, err := os.CreateTemp(filepath.Dir(path), ".migration-restore-*.jsonl")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		_ = plaintext.Close()
		_ = os.Remove(plaintext.Name())
	}
	if err := backupcrypto.Decrypt(plaintext, source, masterKeys); err != nil {
		cleanup()
		return "", nil, err
	}
	if err := plaintext.Sync(); err != nil {
		cleanup()
		return "", nil, err
	}
	if err := plaintext.Close(); err != nil {
		_ = os.Remove(plaintext.Name())
		return "", nil, err
	}
	return plaintext.Name(), func() { _ = os.Remove(plaintext.Name()) }, nil
}

func fileSHA256(path string) ([sha256.Size]byte, error) {
	var result [sha256.Size]byte
	file, err := os.Open(path)
	if err != nil {
		return result, err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return result, err
	}
	copy(result[:], hash.Sum(nil))
	return result, nil
}

func scrubAndRemove(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	zeros := make([]byte, 64<<10)
	remaining := info.Size()
	for remaining > 0 {
		count := int64(len(zeros))
		if count > remaining {
			count = remaining
		}
		if _, err := file.Write(zeros[:count]); err != nil {
			_ = file.Close()
			return err
		}
		remaining -= count
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Remove(path)
}

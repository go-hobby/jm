package audit

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type AuditRotationStats struct {
	SQLRecords        int64
	EncryptionRecords int64
	SpoolFiles        int64
}

// RotateAuditEncryption re-encrypts records and fallback spool files that
// were written with an old audit key. The caller must stop the proxy so the
// spool directory is not being appended concurrently.
func RotateAuditEncryption(ctx context.Context, dsn, spoolDir string) (AuditRotationStats, error) {
	var stats AuditRotationStats
	current, err := newValueCipher(os.Getenv("JM_AUDIT_ENCRYPTION_KEY"))
	if err != nil {
		return stats, err
	}
	if current == nil {
		return stats, fmt.Errorf("JM_AUDIT_ENCRYPTION_KEY is required")
	}
	allCiphers, err := auditValueCiphersFromEnv()
	if err != nil {
		return stats, err
	}
	if len(allCiphers) == 0 {
		return stats, fmt.Errorf("audit key ring is empty")
	}

	db, postgres, err := openAuditDB(dsn)
	if err != nil {
		return stats, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		return stats, err
	}
	if stats.SQLRecords, err = rotateSQLAuditRows(ctx, db, postgres, current, allCiphers); err != nil {
		return stats, err
	}
	if stats.EncryptionRecords, err = rotateEncryptionAuditRows(ctx, db, postgres, current, allCiphers); err != nil {
		return stats, err
	}
	if stats.SpoolFiles, err = rotateSpoolFiles(spoolDir, current, allCiphers); err != nil {
		return stats, err
	}
	return stats, nil
}

func rotateSQLAuditRows(ctx context.Context, db *sql.DB, postgres bool, current *valueCipher, allCiphers []*valueCipher) (int64, error) {
	table, idColumn := "jm_sql_audit", "id"
	var contentTable int
	countQuery := "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE() AND TABLE_NAME='jm_sql_audit_content'"
	if postgres {
		countQuery = "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=CURRENT_SCHEMA() AND table_name='jm_sql_audit_content'"
	}
	if err := db.QueryRowContext(ctx, countQuery).Scan(&contentTable); err != nil {
		return 0, err
	}
	if contentTable != 0 {
		table, idColumn = "jm_sql_audit_content", "audit_id"
	}
	var rotated int64
	var lastID int64
	selectQuery := `SELECT ` + idColumn + `,original_sql,executed_sql FROM ` + table + `
		WHERE ` + idColumn + ` > ? AND (
			(original_sql <> '' AND original_sql LIKE 'enc:v1:%')
			OR (executed_sql <> '' AND executed_sql LIKE 'enc:v1:%')
		)
		ORDER BY ` + idColumn + ` LIMIT 200`
	for {
		rows, err := db.QueryContext(ctx, bindAuditSQL(selectQuery, postgres), lastID)
		if err != nil {
			return rotated, err
		}
		type pendingRow struct {
			id                 int64
			original, executed string
			changeOriginal     bool
			changeExecuted     bool
		}
		pending := make([]pendingRow, 0, 200)
		for rows.Next() {
			var item pendingRow
			if err := rows.Scan(&item.id, &item.original, &item.executed); err != nil {
				rows.Close()
				return rotated, err
			}
			lastID = item.id
			if item.original, item.changeOriginal, err = rotateAuditValue(item.original, current, allCiphers); err != nil {
				rows.Close()
				return rotated, fmt.Errorf("rotate %s.original_sql id=%d: %w", table, item.id, err)
			}
			if item.executed, item.changeExecuted, err = rotateAuditValue(item.executed, current, allCiphers); err != nil {
				rows.Close()
				return rotated, fmt.Errorf("rotate %s.executed_sql id=%d: %w", table, item.id, err)
			}
			if item.changeOriginal || item.changeExecuted {
				pending = append(pending, item)
			}
		}
		closeErr := rows.Close()
		if closeErr != nil {
			return rotated, closeErr
		}
		if len(pending) == 0 {
			if lastID == 0 {
				return rotated, nil
			}
			var remaining int
			remainingQuery := `SELECT COUNT(*) FROM ` + table + ` WHERE ` + idColumn + ` > ? AND (
				(original_sql <> '' AND original_sql LIKE 'enc:v1:%')
				OR (executed_sql <> '' AND executed_sql LIKE 'enc:v1:%')
			)`
			err := db.QueryRowContext(ctx, bindAuditSQL(remainingQuery, postgres), lastID).Scan(&remaining)
			if err != nil || remaining == 0 {
				return rotated, err
			}
			continue
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return rotated, err
		}
		for _, item := range pending {
			if _, err := tx.ExecContext(ctx,
				bindAuditSQL("UPDATE "+table+" SET original_sql=?, executed_sql=? WHERE "+idColumn+"=?", postgres),
				item.original, item.executed, item.id); err != nil {
				_ = tx.Rollback()
				return rotated, err
			}
			rotated++
		}
		if err := tx.Commit(); err != nil {
			return rotated, err
		}
	}
}

func rotateEncryptionAuditRows(ctx context.Context, db *sql.DB, postgres bool, current *valueCipher, allCiphers []*valueCipher) (int64, error) {
	var rotated int64
	var lastID int64
	for {
		rows, err := db.QueryContext(ctx, bindAuditSQL(`SELECT id,plain_value,cipher_value
			FROM jm_encrypt_audit
			WHERE id > ? AND (
				(plain_value <> '' AND plain_value LIKE 'enc:v1:%')
				OR (cipher_value <> '' AND cipher_value LIKE 'enc:v1:%')
			)
			ORDER BY id LIMIT 200`, postgres), lastID)
		if err != nil {
			return rotated, err
		}
		type pendingRow struct {
			id               int64
			plain, encrypted string
			changePlain      bool
			changeEncrypted  bool
		}
		pending := make([]pendingRow, 0, 200)
		for rows.Next() {
			var item pendingRow
			if err := rows.Scan(&item.id, &item.plain, &item.encrypted); err != nil {
				rows.Close()
				return rotated, err
			}
			lastID = item.id
			if item.plain, item.changePlain, err = rotateAuditValue(item.plain, current, allCiphers); err != nil {
				rows.Close()
				return rotated, fmt.Errorf("rotate jm_encrypt_audit.plain_value id=%d: %w", item.id, err)
			}
			if item.encrypted, item.changeEncrypted, err = rotateAuditValue(item.encrypted, current, allCiphers); err != nil {
				rows.Close()
				return rotated, fmt.Errorf("rotate jm_encrypt_audit.cipher_value id=%d: %w", item.id, err)
			}
			if item.changePlain || item.changeEncrypted {
				pending = append(pending, item)
			}
		}
		closeErr := rows.Close()
		if closeErr != nil {
			return rotated, closeErr
		}
		if len(pending) == 0 {
			var remaining int
			err := db.QueryRowContext(ctx, bindAuditSQL(`SELECT COUNT(*) FROM jm_encrypt_audit
				WHERE id > ? AND (
					(plain_value <> '' AND plain_value LIKE 'enc:v1:%')
					OR (cipher_value <> '' AND cipher_value LIKE 'enc:v1:%')
				)`, postgres), lastID).Scan(&remaining)
			if err != nil || remaining == 0 {
				return rotated, err
			}
			continue
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return rotated, err
		}
		for _, item := range pending {
			if _, err := tx.ExecContext(ctx,
				bindAuditSQL("UPDATE jm_encrypt_audit SET plain_value=?, cipher_value=? WHERE id=?", postgres),
				item.plain, item.encrypted, item.id); err != nil {
				_ = tx.Rollback()
				return rotated, err
			}
			rotated++
		}
		if err := tx.Commit(); err != nil {
			return rotated, err
		}
	}
}

func rotateAuditValue(value string, current *valueCipher, allCiphers []*valueCipher) (string, bool, error) {
	if !strings.HasPrefix(value, "enc:v1:") {
		return value, false, nil
	}
	if _, err := current.decrypt(value); err == nil {
		return value, false, nil
	}
	var lastErr error
	for _, candidate := range allCiphers {
		plain, err := candidate.decrypt(value)
		if err != nil {
			lastErr = err
			continue
		}
		encrypted, err := current.encrypt(plain)
		if err != nil {
			return "", false, err
		}
		return encrypted, true, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no audit key was available")
	}
	return "", false, lastErr
}

func rotateSpoolFiles(directory string, current *valueCipher, allCiphers []*valueCipher) (int64, error) {
	if strings.TrimSpace(directory) == "" {
		return 0, nil
	}
	paths, err := filepath.Glob(filepath.Join(directory, "*.spool"))
	if err != nil {
		return 0, err
	}
	sort.Strings(paths)
	var rotated int64
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return rotated, err
		}
		payload := string(raw)
		if !strings.HasPrefix(payload, "enc:v1:") {
			continue
		}
		if _, err := current.decrypt(payload); err == nil {
			continue
		}
		var plain string
		decrypted := false
		var lastErr error
		for _, candidate := range allCiphers {
			plain, lastErr = candidate.decrypt(payload)
			if lastErr == nil {
				decrypted = true
				break
			}
		}
		if !decrypted {
			return rotated, fmt.Errorf("decrypt spool %s: %w", path, lastErr)
		}
		encrypted, err := current.encrypt(plain)
		if err != nil {
			return rotated, err
		}
		temp := path + ".rotate"
		file, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return rotated, err
		}
		_, writeErr := file.WriteString(encrypted)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		closeErr := file.Close()
		if writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			_ = os.Remove(temp)
			return rotated, writeErr
		}
		if err := os.Rename(temp, path); err != nil {
			_ = os.Remove(temp)
			return rotated, err
		}
		rotated++
	}
	return rotated, nil
}

package migrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	migrationLockName              = "datasafe_schema_migrations"
	migrationLockTimeout           = 30 * time.Second
	postgresMigrationLockKey int64 = 0x4441544153414645
)

type migration struct {
	version     string
	description string
	up          func(*gorm.DB) error
}

type schemaMigrationRecord struct {
	Version   string    `gorm:"column:version;size:128;primaryKey"`
	Checksum  string    `gorm:"column:checksum;size:64;not null"`
	AppliedAt time.Time `gorm:"column:applied_at;not null"`
}

func (*schemaMigrationRecord) TableName() string {
	return "schema_migrations"
}

var registeredMigrations = []migration{
	{
		version:     "202612150000_create_datasafe_schema",
		description: "create all DataSafe tables",
		up:          createDataSafeSchema,
	},
	{
		version:     "202612150001_add_strategy_number",
		description: "add cnf_strategy.number",
		up: func(db *gorm.DB) error {
			return addColumnIfMissing(db, &cnfStrategy{}, "Number")
		},
	},
	{
		version:     "202612150002_create_strategy_audit_log",
		description: "create cnf_strategy_audit_log",
		up: func(db *gorm.DB) error {
			return createTableIfMissing(db, &cnfStrategyAuditLog{})
		},
	},
	{
		version:     "202612150003_align_existing_schema",
		description: "add model columns missing from older DataSafe databases",
		up:          alignExistingSchema,
	},
	{
		version:     "202612150004_seed_default_data",
		description: "insert DataSafe default algorithms, roles, permissions and admin",
		up:          seedDefaultData,
	},
	{
		version:     "202612160005_create_scheduled_source_backup",
		description: "create scheduled source backup tables and menu permissions",
		up: func(db *gorm.DB) error {
			if err := createTableIfMissing(db, &cnfBackupSchedule{}); err != nil {
				return err
			}
			if err := createTableIfMissing(db, &cnfBackupRecord{}); err != nil {
				return err
			}
			return seedBackupMenusAndPermissions(db)
		},
	},
	{
		version:     "202612160006_add_backup_record_tables",
		description: "record the encrypted tables included in each backup",
		up: func(db *gorm.DB) error {
			return addColumnIfMissing(db, &cnfBackupRecord{}, "TablesJSON")
		},
	},
	{
		version:     "202612160007_create_task_error_log",
		description: "create aggregated task execution error log table",
		up: func(db *gorm.DB) error {
			return createTableIfMissing(db, &cnfTaskErrorLog{})
		},
	},
	{
		version:     "202612170008_create_proxy_runtime_settings",
		description: "create proxy runtime settings and management permissions",
		up: func(db *gorm.DB) error {
			if err := createTableIfMissing(db, &cnfProxySetting{}); err != nil {
				return err
			}
			if err := seedProxyRuntimeSetting(db); err != nil {
				return err
			}
			return seedProxyRuntimeSettingsMenusAndPermissions(db)
		},
	},
	{
		version:     "202612170009_add_proxy_server_version",
		description: "add proxy server version to runtime settings",
		up: func(db *gorm.DB) error {
			return addColumnIfMissing(db, &cnfProxySetting{}, "ProxyServerVersion")
		},
	},
	{
		version:     "202612170010_add_proxy_server_version_suffix",
		description: "add proxy server version suffix to runtime settings",
		up: func(db *gorm.DB) error {
			return addColumnIfMissing(db, &cnfProxySetting{}, "ProxyServerVersionSuffix")
		},
	},
	{
		version:     "202612170011_ensure_report_count_unique_index",
		description: "ensure ss_count_time unique key for atomic batch counters",
		up:          ensureReportCountUniqueIndex,
	},
	{
		version:     "202612180012_add_sharding_sphere_data_source_ids",
		description: "add multiple data source ids for ShardingSphere applications",
		up:          addShardingSphereDataSourceIds,
	},
	{
		version:     "202612250013_add_sql_audit_menu",
		description: "add SQL execution audit menu and role permissions",
		up:          seedSQLAuditMenuAndPermissions,
	},
	{
		version:     "202612250014_add_sql_audit_exec_permission",
		description: "add SQL execution action for super administrators",
		up:          seedSQLAuditExecPermission,
	},
	{
		version:     "202612250015_add_application_ip_access_lists",
		description: "add client IP allow and deny lists for proxy applications",
		up: func(db *gorm.DB) error {
			if err := addColumnIfMissing(db, &cnfShardingSphere{}, "WhiteList"); err != nil {
				return err
			}
			return addColumnIfMissing(db, &cnfShardingSphere{}, "BlackList")
		},
	},
	{
		version:     "202612270016_add_proxy_listen_port",
		description: "add proxy listen port to runtime settings",
		up: func(db *gorm.DB) error {
			if err := addColumnIfMissing(db, &cnfProxySetting{}, "ProxyPort"); err != nil {
				return err
			}
			return db.Model(&cnfProxySetting{}).
				Where("id = ? AND (proxy_port IS NULL OR proxy_port < 1 OR proxy_port > 65535)", 1).
				UpdateColumn("proxy_port", 3307).Error
		},
	},
	{
		version:     "202612270017_unify_role_permission_navigation",
		description: "unify role permission names and sidebar order",
		up:          unifyRolePermissionNavigation,
	},
	{
		version:     "202612270018_normalize_proxy_version_suffix",
		description: "replace internal product code in advertised MySQL version suffix",
		up: func(db *gorm.DB) error {
			return db.Model(&cnfProxySetting{}).
				Where("id = ? AND proxy_server_version_suffix IN ?", 1, []string{"jm 2.0.0", "jm v2.0.0"}).
				UpdateColumn("proxy_server_version_suffix", "DataSafe 2.0.0").Error
		},
	},
	{
		version:     "202612270019_add_sql_audit_storage_settings",
		description: "add selectable SQL audit storage settings with MySQL default",
		up: func(db *gorm.DB) error {
			for _, field := range []string{"SQLAuditStorage", "ClickHouseURL", "ClickHouseDatabase", "ClickHouseUsername", "ClickHousePassword"} {
				if err := addColumnIfMissing(db, &cnfProxySetting{}, field); err != nil {
					return err
				}
			}
			return db.Model(&cnfProxySetting{}).
				Where("id = ? AND (sql_audit_storage IS NULL OR sql_audit_storage = '')", 1).
				Updates(map[string]any{
					"sql_audit_storage":   "mysql",
					"clickhouse_database": "jm_audit",
				}).Error
		},
	},
	{
		version:     "202612270020_add_service_restart_permission",
		description: "add permission for restarting the unified service process from runtime settings",
		up:          seedServiceRestartPermission,
	},
	{
		version:     "202612270021_add_datasource_pool_size_setting",
		description: "add datasource backend connection pool size to runtime settings",
		up: func(db *gorm.DB) error {
			if err := addColumnIfMissing(db, &cnfProxySetting{}, "DataSourceMaxPoolSize"); err != nil {
				return err
			}
			return db.Model(&cnfProxySetting{}).
				Where("id = ? AND (datasource_max_pool_size IS NULL OR datasource_max_pool_size < 1 OR datasource_max_pool_size > 4096)", 1).
				UpdateColumn("datasource_max_pool_size", 64).Error
		},
	},
	{
		version:     "202612270022_add_proxy_tls_configuration",
		description: "add MySQL proxy TLS certificate storage, runtime settings and menu permissions",
		up:          seedProxyTLSConfiguration,
	},
	{
		version:     "202612270023_enforce_page_managed_proxy_tls",
		description: "make the page the only source for MySQL proxy 3307 TLS settings",
		up: func(db *gorm.DB) error {
			return db.Model(&cnfTLSSetting{}).
				Where("id = ?", 1).
				UpdateColumn("frontend_configured", 1).Error
		},
	},
	{
		version:     "202612270024_add_schema_column_comments",
		description: "add Chinese remarks to every column in DataSafe-created tables",
		up:          applyAllSchemaColumnComments,
	},
	{
		version:     "202612280025_import_srun_statistics_credentials",
		description: "seed ClickHouse credentials from the Srun statistics configuration",
		up:          seedClickHouseCredentialsFromSrunConf,
	},
	{
		version:     "202612280026_configure_sql_audit_technical_recording",
		description: "store technical SQL audit records only when explicitly enabled",
		up: func(db *gorm.DB) error {
			if err := addColumnIfMissing(db, &cnfProxySetting{}, "RecordTechnicalSQL"); err != nil {
				return err
			}
			return applyModelColumnComments(db, &cnfProxySetting{})
		},
	},
	{
		version:     "202612280027_add_tls_certificate_download_permission",
		description: "grant the TLS certificate download endpoint to administrator roles",
		up:          seedTLSCertificateDetailPermission,
	},
	{
		version:     "202612280028_add_postgresql_tls_data_source",
		description: "add PostgreSQL TLS mode and certificate reference to data sources",
		up: func(db *gorm.DB) error {
			for _, field := range []string{"PostgresSSLMode", "TLSCertificateID"} {
				if err := addColumnIfMissing(db, &cnfDataSource{}, field); err != nil {
					return err
				}
			}
			return applyModelColumnComments(db, &cnfDataSource{})
		},
	},
	{
		version:     "202612280029_add_postgresql_sql_audit_storage",
		description: "add PostgreSQL SQL audit storage connection settings",
		up: func(db *gorm.DB) error {
			for _, field := range []string{
				"PostgreSQLAuditHost", "PostgreSQLAuditPort", "PostgreSQLAuditDatabase",
				"PostgreSQLAuditSchema", "PostgreSQLAuditUsername", "PostgreSQLAuditPassword",
				"PostgreSQLAuditSSLMode", "PostgreSQLAuditCAPath",
			} {
				if err := addColumnIfMissing(db, &cnfProxySetting{}, field); err != nil {
					return err
				}
			}
			return applyModelColumnComments(db, &cnfProxySetting{})
		},
	},
	{
		version:     "202612280030_remove_postgresql_sql_audit_connection_settings",
		description: "remove redundant PostgreSQL SQL audit connection fields",
		up: func(db *gorm.DB) error {
			if strings.EqualFold(db.Dialector.Name(), "sqlite") {
				// SQLite tests run migrations inside one outer transaction and
				// cannot execute table-rebuild DROP COLUMN from this helper.
				// The ORM model no longer exposes or uses these columns.
				return nil
			}
			for _, field := range []string{
				"PostgreSQLAuditHost", "PostgreSQLAuditPort", "PostgreSQLAuditDatabase",
				"PostgreSQLAuditSchema", "PostgreSQLAuditUsername", "PostgreSQLAuditPassword",
				"PostgreSQLAuditSSLMode", "PostgreSQLAuditCAPath",
			} {
				if err := dropColumnIfExists(db, &cnfProxySetting{}, field); err != nil {
					return err
				}
			}
			return nil
		},
	},
}

func unifyRolePermissionNavigation(db *gorm.DB) error {
	for _, menu := range defaultMenus() {
		updates := map[string]any{
			"name":    menu.Name,
			"parent":  menu.Parent,
			"path":    menu.Path,
			"url":     menu.URL,
			"order":   menu.Order,
			"method":  menu.Method,
			"is_menu": menu.IsMenu,
		}
		if err := db.Model(&rabcMenu{}).Where("id = ?", menu.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("unify role permission menu %d: %w", menu.ID, err)
		}
	}
	return nil
}

func addShardingSphereDataSourceIds(db *gorm.DB) error {
	if err := addColumnIfMissing(db, &cnfShardingSphere{}, "DataSourceIDsJSON"); err != nil {
		return err
	}
	var rows []cnfShardingSphere
	if err := db.Select("id", "data_source_id", "data_source_ids").Find(&rows).Error; err != nil {
		return fmt.Errorf("load ShardingSphere applications: %w", err)
	}
	for _, row := range rows {
		if strings.TrimSpace(row.DataSourceIDsJSON) != "" || row.DataSourceID <= 0 {
			continue
		}
		data, err := json.Marshal([]int64{row.DataSourceID})
		if err != nil {
			return err
		}
		if err := db.Model(&cnfShardingSphere{}).Where("id = ?", row.ID).UpdateColumn("data_source_ids", string(data)).Error; err != nil {
			return fmt.Errorf("backfill ShardingSphere application %d data sources: %w", row.ID, err)
		}
	}
	return nil
}

// Run applies pending migrations using GORM so the same migration definitions
// work with different database dialects.
func Run(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("database is nil")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	return db.WithContext(ctx).Connection(func(connDB *gorm.DB) error {
		// Each migration owns its transaction/lock strategy. In particular,
		// SQLite uses a single outer transaction for its write lock.
		connDB = connDB.Session(&gorm.Session{SkipDefaultTransaction: true})
		dialect := strings.ToLower(strings.TrimSpace(connDB.Dialector.Name()))
		if dialect == "sqlite" {
			return runSQLiteMigration(connDB)
		}

		release, err := acquireMigrationLock(ctx, connDB, dialect)
		if err != nil {
			return err
		}
		runErr := runRegisteredMigrations(connDB)
		if runErr == nil {
			// Self-heal missing core tables even when their migration version is
			// already recorded. This covers tables removed outside DataSafe or
			// restored from an inconsistent management database backup.
			runErr = createDataSafeSchema(connDB)
		}
		releaseErr := release()
		if runErr != nil {
			return runErr
		}
		return releaseErr
	})
}

func runSQLiteMigration(db *gorm.DB) (err error) {
	if err := db.Exec("BEGIN IMMEDIATE").Error; err != nil {
		return fmt.Errorf("acquire sqlite migration lock: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = db.Exec("ROLLBACK").Error
		}
	}()

	if err := runRegisteredMigrations(db); err != nil {
		return err
	}
	if err := createDataSafeSchema(db); err != nil {
		return err
	}
	if err := db.Exec("COMMIT").Error; err != nil {
		return fmt.Errorf("commit sqlite migrations: %w", err)
	}
	committed = true
	return nil
}

func runRegisteredMigrations(db *gorm.DB) error {
	if !db.Migrator().HasTable(&schemaMigrationRecord{}) {
		if err := db.Migrator().CreateTable(&schemaMigrationRecord{}); err != nil {
			return fmt.Errorf("create schema_migrations: %w", err)
		}
	}

	var records []schemaMigrationRecord
	if err := db.Order("version").Find(&records).Error; err != nil {
		return fmt.Errorf("load schema migrations: %w", err)
	}
	applied := make(map[string]string, len(records))
	for _, record := range records {
		applied[record.Version] = record.Checksum
	}

	for _, item := range registeredMigrations {
		checksum := migrationChecksum([]byte(item.version + "\x00" + item.description))
		if previous, exists := applied[item.version]; exists {
			if previous != checksum {
				return fmt.Errorf(
					"migration %s checksum changed: applied=%s current=%s",
					item.version,
					previous,
					checksum,
				)
			}
			continue
		}

		if err := item.up(db); err != nil {
			return fmt.Errorf("apply migration %s: %w", item.version, err)
		}
		record := schemaMigrationRecord{
			Version:   item.version,
			Checksum:  checksum,
			AppliedAt: time.Now(),
		}
		if err := db.Create(&record).Error; err != nil {
			return fmt.Errorf("record migration %s: %w", item.version, err)
		}
		applied[item.version] = checksum
	}
	return nil
}

func migrationChecksum(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

type migrationRelease func() error

func acquireMigrationLock(ctx context.Context, db *gorm.DB, dialect string) (migrationRelease, error) {
	switch dialect {
	case "mysql", "mariadb":
		return acquireMySQLMigrationLock(ctx, db)
	case "postgres", "postgresql":
		return acquirePostgresMigrationLock(ctx, db)
	case "sqlserver":
		return acquireSQLServerMigrationLock(ctx, db)
	default:
		return nil, fmt.Errorf("migration locking is not supported for database dialect %q", dialect)
	}
}

func acquireMySQLMigrationLock(ctx context.Context, db *gorm.DB) (migrationRelease, error) {
	var acquired sql.NullInt64
	if err := db.WithContext(ctx).Raw(
		"SELECT GET_LOCK(?, ?)",
		migrationLockName,
		int64(migrationLockTimeout/time.Second),
	).Row().Scan(&acquired); err != nil {
		return nil, fmt.Errorf("acquire mysql migration lock: %w", err)
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return nil, fmt.Errorf("mysql migration lock timeout")
	}
	return func() error {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released sql.NullInt64
		if err := db.WithContext(releaseCtx).Raw(
			"SELECT RELEASE_LOCK(?)",
			migrationLockName,
		).Row().Scan(&released); err != nil {
			return fmt.Errorf("release mysql migration lock: %w", err)
		}
		return nil
	}, nil
}

func acquirePostgresMigrationLock(ctx context.Context, db *gorm.DB) (migrationRelease, error) {
	lockCtx, cancel := context.WithTimeout(ctx, migrationLockTimeout)
	defer cancel()
	for {
		var acquired bool
		if err := db.WithContext(lockCtx).Raw(
			"SELECT pg_try_advisory_lock(?)",
			postgresMigrationLockKey,
		).Row().Scan(&acquired); err != nil {
			return nil, fmt.Errorf("acquire postgres migration lock: %w", err)
		}
		if acquired {
			break
		}
		select {
		case <-lockCtx.Done():
			return nil, fmt.Errorf("postgres migration lock timeout: %w", lockCtx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}

	return func() error {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released bool
		if err := db.WithContext(releaseCtx).Raw(
			"SELECT pg_advisory_unlock(?)",
			postgresMigrationLockKey,
		).Row().Scan(&released); err != nil {
			return fmt.Errorf("release postgres migration lock: %w", err)
		}
		if !released {
			return fmt.Errorf("postgres migration lock was not held")
		}
		return nil
	}, nil
}

func acquireSQLServerMigrationLock(ctx context.Context, db *gorm.DB) (migrationRelease, error) {
	const acquireSQL = `
DECLARE @result int;
EXEC @result = sp_getapplock
  @Resource = ?,
  @LockMode = 'Exclusive',
  @LockOwner = 'Session',
  @LockTimeout = ?;
SELECT @result;`

	var result int
	if err := db.WithContext(ctx).Raw(
		acquireSQL,
		migrationLockName,
		int(migrationLockTimeout/time.Millisecond),
	).Row().Scan(&result); err != nil {
		return nil, fmt.Errorf("acquire sqlserver migration lock: %w", err)
	}
	if result < 0 {
		return nil, fmt.Errorf("sqlserver migration lock failed with code %d", result)
	}

	return func() error {
		const releaseSQL = `
DECLARE @result int;
EXEC @result = sp_releaseapplock
  @Resource = ?,
  @LockOwner = 'Session';
SELECT @result;`
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := db.WithContext(releaseCtx).Raw(
			releaseSQL,
			migrationLockName,
		).Row().Scan(&result); err != nil {
			return fmt.Errorf("release sqlserver migration lock: %w", err)
		}
		if result < 0 {
			return fmt.Errorf("sqlserver migration unlock failed with code %d", result)
		}
		return nil
	}, nil
}

package migrations

import (
	"fmt"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMigrationDefinitionsAreOrderedAndUnique(t *testing.T) {
	if len(registeredMigrations) == 0 {
		t.Fatal("no migrations are registered")
	}
	seen := make(map[string]bool, len(registeredMigrations))
	previous := ""
	for _, item := range registeredMigrations {
		if !strings.HasPrefix(item.version, "2026") {
			t.Errorf("migration version %q is not dated", item.version)
		}
		if strings.HasSuffix(item.version, ".sql") {
			t.Errorf("migration version %q must not depend on a .sql file", item.version)
		}
		if previous >= item.version {
			t.Errorf("migrations are not strictly ordered: %s before %s", previous, item.version)
		}
		if seen[item.version] {
			t.Errorf("duplicate migration version %s", item.version)
		}
		if item.description == "" || item.up == nil {
			t.Errorf("migration %s is incomplete", item.version)
		}
		seen[item.version] = true
		previous = item.version
	}
}

func TestMigrationChecksumChangesWithContent(t *testing.T) {
	first := migrationChecksum([]byte("SELECT 1"))
	second := migrationChecksum([]byte("SELECT 2"))
	if first == second {
		t.Fatal("expected different migration content to produce different checksums")
	}
}

func TestRunWithSQLite(t *testing.T) {
	db := openSQLiteTestDB(t)

	if err := Run(db); err != nil {
		t.Fatalf("first Run returned an error: %v", err)
	}
	if err := Run(db); err != nil {
		t.Fatalf("second Run returned an error: %v", err)
	}

	for _, model := range dataSafeSchemaModels() {
		if !db.Migrator().HasTable(model) {
			t.Errorf("migration did not create table %T", model)
		}
	}
	if !db.Migrator().HasTable(&schemaMigrationRecord{}) {
		t.Fatal("migration did not create schema_migrations")
	}

	assertRowCount(t, db, &cnfAlgo{}, 14)
	assertRowCount(t, db, &rabcMenu{}, 46)
	assertRowCount(t, db, &rabcRole{}, 2)
	assertRowCount(t, db, &rabcPermission{}, 2)
	assertRowCount(t, db, &ssUser{}, 1)
	assertRowCount(t, db, &schemaMigrationRecord{}, int64(len(registeredMigrations)))

	var algorithms []cnfAlgo
	if err := db.Order("id").Find(&algorithms).Error; err != nil {
		t.Fatalf("load default algorithms: %v", err)
	}
	for _, algorithm := range algorithms {
		if algorithm.Type == 1 && len(algorithm.Keys) != 16 {
			t.Errorf("algorithm %s has key length %d, want 16", algorithm.Value, len(algorithm.Keys))
		}
		if algorithm.Default != 1 || algorithm.Achieve != 1 {
			t.Errorf("algorithm %s was not seeded as a system default", algorithm.Value)
		}
	}

	var admin ssUser
	if err := db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("load default admin: %v", err)
	}
	if admin.Password != "e10adc3949ba59abbe56e057f20f883e" || admin.UserRole != 1 || admin.Status != 1 {
		t.Fatalf("unexpected default admin: %#v", admin)
	}

	var superPermission rabcPermission
	if err := db.Where("role_id = ?", 1).First(&superPermission).Error; err != nil {
		t.Fatalf("load super administrator permission: %v", err)
	}
	if !strings.Contains(","+superPermission.MenuIDs+",", ",46,") {
		t.Fatalf("super administrator does not have SQL execute permission: %s", superPermission.MenuIDs)
	}
	var administratorPermission rabcPermission
	if err := db.Where("role_id = ?", 2).First(&administratorPermission).Error; err != nil {
		t.Fatalf("load administrator permission: %v", err)
	}
	if strings.Contains(","+administratorPermission.MenuIDs+",", ",46,") {
		t.Fatalf("ordinary administrator unexpectedly has SQL execute permission: %s", administratorPermission.MenuIDs)
	}
}

func TestRunSQLiteAddsColumnsToExistingTables(t *testing.T) {
	db := openSQLiteTestDB(t)
	legacyStatements := []string{
		"CREATE TABLE cnf_data_source (id integer PRIMARY KEY, `schema` varchar(64) NOT NULL DEFAULT '')",
		"CREATE TABLE cnf_sharding_sphere (id integer PRIMARY KEY, data_source_id integer NOT NULL)",
		"CREATE TABLE cnf_strategy (id integer PRIMARY KEY, type varchar(32) NOT NULL, algo_type integer NOT NULL DEFAULT 1)",
		"CREATE TABLE cnf_task (id integer PRIMARY KEY, prop varchar(64))",
		"CREATE TABLE cnf_proxy_setting (id integer PRIMARY KEY, sql_show integer NOT NULL DEFAULT 0, system_log_level varchar(16) NOT NULL DEFAULT 'ERROR', command_executor_size integer NOT NULL DEFAULT 0, proxy_server_version varchar(128) NOT NULL DEFAULT '', proxy_server_version_suffix varchar(255) NOT NULL DEFAULT '', created_at integer NOT NULL DEFAULT 0, updated_at integer NOT NULL DEFAULT 0)",
	}
	for _, statement := range legacyStatements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("create legacy table: %v", err)
		}
	}

	if err := Run(db); err != nil {
		t.Fatalf("Run on legacy schema returned an error: %v", err)
	}

	checks := []struct {
		model any
		field string
	}{
		{&cnfDataSource{}, "CAPath"},
		{&cnfDataSource{}, "TruststorePath"},
		{&cnfDataSource{}, "MySQLTLSVersion"},
		{&cnfShardingSphere{}, "WhiteList"},
		{&cnfShardingSphere{}, "BlackList"},
		{&cnfShardingSphere{}, "DataSourceIDsJSON"},
		{&cnfStrategy{}, "Number"},
		{&cnfTask{}, "Duration"},
		{&cnfProxySetting{}, "ProxyPort"},
	}
	for _, check := range checks {
		if !db.Migrator().HasColumn(check.model, check.field) {
			t.Errorf("migration did not add legacy column %T.%s", check.model, check.field)
		}
	}
}

func TestRunBackfillsLegacyShardingSphereDataSourceIds(t *testing.T) {
	db := openSQLiteTestDB(t)
	if err := db.Exec("CREATE TABLE cnf_sharding_sphere (id integer PRIMARY KEY, data_source_id integer NOT NULL)").Error; err != nil {
		t.Fatalf("create legacy cnf_sharding_sphere: %v", err)
	}
	if err := db.Exec("INSERT INTO cnf_sharding_sphere (id, data_source_id) VALUES (1, 7)").Error; err != nil {
		t.Fatalf("insert legacy cnf_sharding_sphere: %v", err)
	}
	if err := Run(db); err != nil {
		t.Fatalf("Run returned an error: %v", err)
	}
	var stored cnfShardingSphere
	if err := db.First(&stored, 1).Error; err != nil {
		t.Fatalf("load migrated cnf_sharding_sphere: %v", err)
	}
	if stored.DataSourceIDsJSON != "[7]" {
		t.Fatalf("migrated data_source_ids = %q, want %q", stored.DataSourceIDsJSON, "[7]")
	}
}

func TestRunRecreatesMissingCoreTableEvenWhenMigrationIsRecorded(t *testing.T) {
	db := openSQLiteTestDB(t)
	if err := Run(db); err != nil {
		t.Fatalf("initial Run returned an error: %v", err)
	}
	if err := db.Migrator().DropTable(&cnfTaskErrorLog{}); err != nil {
		t.Fatalf("drop cnf_task_error_log: %v", err)
	}
	if db.Migrator().HasTable(&cnfTaskErrorLog{}) {
		t.Fatal("cnf_task_error_log still exists after drop")
	}

	if err := Run(db); err != nil {
		t.Fatalf("self-heal Run returned an error: %v", err)
	}
	if !db.Migrator().HasTable(&cnfTaskErrorLog{}) {
		t.Fatal("Run did not recreate missing cnf_task_error_log")
	}
	assertRowCount(t, db, &schemaMigrationRecord{}, int64(len(registeredMigrations)))
}

func TestRunDeduplicatesReportCountsAndAddsUniqueIndex(t *testing.T) {
	db := openSQLiteTestDB(t)
	if err := db.Exec("CREATE TABLE ss_count_time (id integer PRIMARY KEY AUTOINCREMENT, `key` varchar(32) NOT NULL, value integer NOT NULL, created_at integer NOT NULL)").Error; err != nil {
		t.Fatalf("create legacy ss_count_time: %v", err)
	}
	if err := db.Exec("INSERT INTO ss_count_time (`key`, value, created_at) VALUES ('PROTECT', 10, 100), ('PROTECT', 5, 100), ('PROTECT', 7, 200)").Error; err != nil {
		t.Fatalf("insert duplicate ss_count_time rows: %v", err)
	}
	if err := Run(db); err != nil {
		t.Fatalf("Run returned an error: %v", err)
	}
	if !db.Migrator().HasIndex(&ssCountTime{}, "uniq_ss_count_time_key_created") {
		t.Fatal("unique index was not created for ss_count_time")
	}
	var rows []ssCountTime
	if err := db.Order("created_at").Find(&rows).Error; err != nil {
		t.Fatalf("load ss_count_time rows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("ss_count_time row count = %d, want 2", len(rows))
	}
	if rows[0].Value != 15 || rows[1].Value != 7 {
		t.Fatalf("merged ss_count_time values = %d/%d, want 15/7", rows[0].Value, rows[1].Value)
	}
}

func TestRunRejectsChangedChecksum(t *testing.T) {
	db := openSQLiteTestDB(t)
	if err := Run(db); err != nil {
		t.Fatalf("initial Run returned an error: %v", err)
	}
	if err := db.Model(&schemaMigrationRecord{}).
		Where("version = ?", registeredMigrations[0].version).
		Update("checksum", "changed").Error; err != nil {
		t.Fatalf("change recorded checksum: %v", err)
	}
	if err := Run(db); err == nil {
		t.Fatal("expected a changed checksum to fail migration validation")
	}
}

func openSQLiteTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", name)
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite test database: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("get sqlite test connection: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() {
		_ = sqlDB.Close()
	})
	return db
}

func assertRowCount(t *testing.T, db *gorm.DB, model any, want int64) {
	t.Helper()
	var count int64
	if err := db.Model(model).Count(&count).Error; err != nil {
		t.Fatalf("count rows for %T: %v", model, err)
	}
	if count != want {
		t.Errorf("%T row count = %d, want %d", model, count, want)
	}
}

package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"

	"data-safe/app/global/variable"
	dsmodel "data-safe/app/model"
	"data-safe/app/taskrunner"
	dsmigrations "data-safe/migrations"

	"github.com/glebarez/sqlite"
	_ "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestExecuteBatchEncryptAndDecrypt(t *testing.T) {
	backend := os.Getenv("JM_TEST_BACKEND")
	if backend == "" {
		t.Skip("requires disposable MariaDB/MySQL")
	}
	physical, err := sql.Open("mysql", "jm:jm_demo@tcp("+backend+")/physical")
	if err != nil {
		t.Fatal(err)
	}
	defer physical.Close()
	_, _ = physical.Exec("DROP TABLE IF EXISTS jm_batch_people")
	if _, err := physical.Exec("CREATE TABLE jm_batch_people(id BIGINT PRIMARY KEY, phone VARCHAR(4000), note TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := physical.Exec("INSERT INTO jm_batch_people VALUES(1,'13800138000','张三'),(2,'13900139000','李四')"); err != nil {
		t.Fatal(err)
	}
	phone, _ := crypto.New("AES_LIKE", map[string]string{"aes-key-value": "0123456789abcdef", "digest-algorithm-name": "SHA-1", "key-id": "1"})
	note, _ := crypto.New("SM4", map[string]string{"sm4-key": "0123456789abcdef", "sm4-iv": "0123456789abcdef", "sm4-mode": "CBC", "sm4-padding": "PKCS5Padding", "key-id": "2"})
	table := &config.Table{
		Columns: map[string]*config.Column{
			"phone": {Name: "phone", Physical: "phone", Codec: phone, Like: true},
			"note":  {Name: "note", Physical: "note", Codec: note},
		},
		Primary: []string{"id"},
	}
	table.Physical = map[string]*config.Column{"phone": table.Columns["phone"], "note": table.Columns["note"]}
	snapshot := &config.Snapshot{DB: map[string]*config.Database{
		"demo": {Name: "demo", Source: config.Source{Address: backend, Schema: "physical", Username: "jm", Password: "jm_demo", Type: "mysql"}, Tables: map[string]*config.Table{"jm_batch_people": table}},
	}}
	runtime := cluster.New("")
	runtime.Current.Store(&cluster.State{Snapshot: snapshot})

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "batch.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := dsmigrations.Run(db); err != nil {
		t.Fatal(err)
	}
	previousDB := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() {
		variable.GormDb = previousDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	source := dsmodel.CnfDataSourceModel{Name: "demo", Type: "mysql", Ip: "127.0.0.1", Port: 3306, Dbname: "physical", Username: "jm", Password: "jm_demo"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	strategies := []dsmodel.CnfStrategyModel{
		{DataSourceId: source.ID, Table: "jm_batch_people", Columns: "phone", AlgoId: 5, AlgoType: 1, Status: 1},
		{DataSourceId: source.ID, Table: "jm_batch_people", Columns: "note", AlgoId: 2, AlgoType: 1, Status: 1},
	}
	if err := db.Create(&strategies).Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("JM_MIGRATION_DIR", t.TempDir())
	t.Setenv("JM_BATCH_SIZE", "1")
	t.Setenv("SRUN_PROXY_RELOAD_MODE", "container")
	t.Setenv("SRUN_PROXY_RELOAD_FILE", filepath.Join(t.TempDir(), "reload"))

	encryptSpec := taskrunner.Spec{
		TaskID: "task-encrypt", Type: 1, DataSourceID: source.ID, DataSourceName: "demo",
		StrategyIDs: formatIDs(strategies[0].ID),
	}
	affected, err := executeBatchTask(context.Background(), runtime, encryptSpec, func(taskrunner.Progress) {})
	if err != nil || affected != 2 {
		t.Fatalf("encrypt affected=%d err=%v", affected, err)
	}
	var phoneRaw, noteRaw string
	if err := physical.QueryRow("SELECT phone,note FROM jm_batch_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if phoneRaw == "13800138000" || noteRaw != "张三" || !strings.HasSuffix(phoneRaw, "|^|") {
		t.Fatalf("selected encryption mismatch: %q %q", phoneRaw, noteRaw)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("JM_MIGRATION_DIR"), "task-task-encrypt.jsonl")); err != nil {
		t.Fatalf("task backup missing: %v", err)
	}
	var total dsmodel.SsCountModel
	if err := db.Where("`key` = ?", dsmodel.PROTECT_KEY).First(&total).Error; err != nil || total.Value != 2 {
		t.Fatalf("dashboard total=%d err=%v", total.Value, err)
	}
	var phoneStrategy dsmodel.CnfStrategyModel
	if err := db.First(&phoneStrategy, strategies[0].ID).Error; err != nil || phoneStrategy.DataCount != 2 {
		t.Fatalf("strategy data_count=%d err=%v", phoneStrategy.DataCount, err)
	}

	decryptSpec := encryptSpec
	decryptSpec.TaskID = "task-decrypt"
	decryptSpec.Type = 2
	affected, err = executeBatchTask(context.Background(), runtime, decryptSpec, func(taskrunner.Progress) {})
	if err != nil || affected != 2 {
		t.Fatalf("decrypt affected=%d err=%v", affected, err)
	}
	if err := physical.QueryRow("SELECT phone,note FROM jm_batch_people WHERE id=1").Scan(&phoneRaw, &noteRaw); err != nil {
		t.Fatal(err)
	}
	if phoneRaw != "13800138000" || noteRaw != "张三" {
		t.Fatalf("decrypt mismatch: %q %q", phoneRaw, noteRaw)
	}
	if err := db.First(&phoneStrategy, strategies[0].ID).Error; err != nil || phoneStrategy.DataCount != 0 {
		t.Fatalf("decrypted strategy data_count=%d err=%v", phoneStrategy.DataCount, err)
	}
}

func formatIDs(ids ...int64) string {
	var parts []string
	for _, id := range ids {
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	return strings.Join(parts, ",")
}

package migrations

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
)

const defaultSrunConfPath = "/srun3/etc/srun.conf"

// seedClickHouseCredentialsFromSrunConf imports the ClickHouse statistics
// account on fresh installations. Existing runtime credentials are never
// overwritten, so page-managed values survive upgrades.
func seedClickHouseCredentialsFromSrunConf(db *gorm.DB) error {
	path := strings.TrimSpace(os.Getenv("JM_SRUN_CONF"))
	if path == "" {
		path = defaultSrunConfPath
	}
	username, password, err := readSrunStatisticsCredentials(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read %s: %w", path, err)
	}
	if username == "" || password == "" {
		return nil
	}

	var setting cnfProxySetting
	if err := db.Where("id = ?", 1).First(&setting).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		return fmt.Errorf("load proxy runtime settings: %w", err)
	}
	if setting.ClickHouseUsername != "" || setting.ClickHousePassword != "" {
		return nil
	}
	if err := db.Model(&cnfProxySetting{}).
		Where("id = ?", 1).
		Updates(map[string]any{
			"clickhouse_username": username,
			"clickhouse_password": password,
			"updated_at":          time.Now().Unix(),
		}).Error; err != nil {
		return fmt.Errorf("store ClickHouse credentials from srun.conf: %w", err)
	}
	return nil
}

func readSrunStatisticsCredentials(path string) (string, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer file.Close()

	var username, password string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
			value = value[1 : len(value)-1]
		}
		switch key {
		case "statistics_username":
			username = value
		case "statistics_password":
			password = value
		}
	}
	if err := scanner.Err(); err != nil {
		return "", "", err
	}
	return username, password, nil
}

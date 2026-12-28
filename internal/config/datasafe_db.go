package config

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type dataSafeSource struct {
	ID                 int64
	Name, Type         string
	IP, Username       string
	Password, DBName   string
	Schema             string
	Port               int64
	CAPath, TLSVersion string
	PostgresSSLMode    string
	TLSCertificateID   int64
}
type dataSafeTLSCertificate struct {
	ID                int64
	CertPath, KeyPath string
	CAPath            string
	NotAfter          int64
}
type dataSafeAlgorithm struct {
	ID                int64
	Name, Value, Keys string
	Type, Achieve     int
}
type dataSafeStrategy struct {
	ID, DataSourceID, AlgoID int64
	Table, Columns, Type     string
	Status, AlgoType         int
	N, M                     int64
	ReplaceChar, SpecialChar string
}
type dataSafeApp struct {
	ID, DataSourceID         int64
	Username, Password, Name string
	DataSourceIDsJSON        sql.NullString
	WhiteList, BlackList     sql.NullString
}
type dataSafeSettings struct {
	Port            int
	Version, Suffix string
	MaxPoolSize     int
}
type dataSafeRows struct {
	Sources      []dataSafeSource
	Algorithms   []dataSafeAlgorithm
	Strategies   []dataSafeStrategy
	Apps         []dataSafeApp
	Certificates []dataSafeTLSCertificate
	Settings     dataSafeSettings
}

// LoadDataSafeDatabase reads the DataSafe control tables directly and builds
// a validated runtime snapshot in memory. No YAML files or export directory
// are required.
func LoadDataSafeDatabase(ctx context.Context, dsn string, cluster *Cluster) (*Snapshot, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("JM_DATASAFE_DSN is required for datasafe-db source")
	}
	driver := "mysql"
	postgres := strings.HasPrefix(strings.ToLower(strings.TrimSpace(dsn)), "postgres://") ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(dsn)), "postgresql://")
	if postgres {
		driver = "pgx"
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("DataSafe database unavailable: %w", err)
	}
	rows, err := queryDataSafeRows(ctx, db, postgres)
	if err != nil {
		return nil, err
	}
	return buildDataSafeSnapshot(rows, cluster)
}

func queryDataSafeRows(ctx context.Context, db *sql.DB, postgres bool) (dataSafeRows, error) {
	var result dataSafeRows
	quote := func(identifier string) string {
		if postgres {
			return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
		}
		return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
	}
	query := func(sqlText string, scan func(*sql.Rows) error) error {
		rows, err := db.QueryContext(ctx, sqlText)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if err := query("SELECT id,name,type,ip,port,dbname,schema,username,password,ca_path,mysql_tls_version,postgres_ssl_mode,tls_certificate_id FROM cnf_data_source ORDER BY id", func(rows *sql.Rows) error {
		var row dataSafeSource
		if err := rows.Scan(&row.ID, &row.Name, &row.Type, &row.IP, &row.Port, &row.DBName, &row.Schema, &row.Username, &row.Password, &row.CAPath, &row.TLSVersion, &row.PostgresSSLMode, &row.TLSCertificateID); err != nil {
			return err
		}
		result.Sources = append(result.Sources, row)
		return nil
	}); err != nil {
		return result, fmt.Errorf("read DataSafe data sources: %w", err)
	}
	if err := query("SELECT id,name,value,"+quote("keys")+",type,achieve FROM cnf_algo WHERE achieve=1 ORDER BY id", func(rows *sql.Rows) error {
		var row dataSafeAlgorithm
		if err := rows.Scan(&row.ID, &row.Name, &row.Value, &row.Keys, &row.Type, &row.Achieve); err != nil {
			return err
		}
		result.Algorithms = append(result.Algorithms, row)
		return nil
	}); err != nil {
		return result, fmt.Errorf("read DataSafe algorithms: %w", err)
	}
	if err := query("SELECT id,data_source_id,"+quote("table")+","+quote("columns")+
		",algo_id,status,algo_type,n,m,replace_char,special_char FROM cnf_strategy WHERE status=1 ORDER BY id", func(rows *sql.Rows) error {
		var row dataSafeStrategy
		if err := rows.Scan(&row.ID, &row.DataSourceID, &row.Table, &row.Columns, &row.AlgoID, &row.Status, &row.AlgoType, &row.N, &row.M, &row.ReplaceChar, &row.SpecialChar); err != nil {
			return err
		}
		result.Strategies = append(result.Strategies, row)
		return nil
	}); err != nil {
		return result, fmt.Errorf("read DataSafe strategies: %w", err)
	}
	if err := query("SELECT id,username,password,name,data_source_id,data_source_ids,white_list,black_list FROM cnf_sharding_sphere ORDER BY id", func(rows *sql.Rows) error {
		var row dataSafeApp
		if err := rows.Scan(&row.ID, &row.Username, &row.Password, &row.Name, &row.DataSourceID, &row.DataSourceIDsJSON, &row.WhiteList, &row.BlackList); err != nil {
			return err
		}
		result.Apps = append(result.Apps, row)
		return nil
	}); err != nil {
		return result, fmt.Errorf("read DataSafe applications: %w", err)
	}
	if err := query("SELECT id,cert_path,key_path,ca_path,not_after FROM cnf_tls_certificate ORDER BY id", func(rows *sql.Rows) error {
		var row dataSafeTLSCertificate
		if err := rows.Scan(&row.ID, &row.CertPath, &row.KeyPath, &row.CAPath, &row.NotAfter); err != nil {
			return err
		}
		result.Certificates = append(result.Certificates, row)
		return nil
	}); err != nil {
		return result, fmt.Errorf("read DataSafe TLS certificates: %w", err)
	}
	settingRows, err := db.QueryContext(ctx, "SELECT proxy_port,proxy_server_version,proxy_server_version_suffix,datasource_max_pool_size FROM cnf_proxy_setting WHERE id=1")
	if err != nil {
		return result, fmt.Errorf("read DataSafe proxy settings: %w", err)
	}
	defer settingRows.Close()
	if settingRows.Next() {
		if err := settingRows.Scan(&result.Settings.Port, &result.Settings.Version, &result.Settings.Suffix, &result.Settings.MaxPoolSize); err != nil {
			return result, err
		}
	}
	if err := settingRows.Err(); err != nil {
		return result, err
	}
	return result, nil
}

func buildDataSafeSnapshot(input dataSafeRows, localCluster *Cluster) (*Snapshot, error) {
	algorithms := make(map[int64]dataSafeAlgorithm, len(input.Algorithms))
	for _, algorithm := range input.Algorithms {
		algorithms[algorithm.ID] = algorithm
	}
	poolSize := dataSourceMaxPoolSize(input.Settings.MaxPoolSize)
	certificates := make(map[int64]dataSafeTLSCertificate, len(input.Certificates))
	for _, certificate := range input.Certificates {
		certificates[certificate.ID] = certificate
	}
	databases := make(map[string]*Database, len(input.Sources))
	sourceNames := make(map[int64]string, len(input.Sources))
	for _, source := range input.Sources {
		databaseType, err := normalizeDatabaseType(source.Type)
		if err != nil {
			return nil, fmt.Errorf("unsupported DataSafe source type %q", source.Type)
		}
		sourceNames[source.ID] = source.Name
		sourceValue := Source{
			Username: source.Username, Password: source.Password, Type: databaseType,
			Max: poolSize, Timeout: 5000,
			Address: fmt.Sprintf("%s:%d", source.IP, source.Port),
			TLS:     strings.TrimSpace(source.CAPath) != "", CAPath: strings.TrimSpace(source.CAPath),
			TLSVersion: strings.TrimSpace(source.TLSVersion),
		}
		if databaseType == "postgres" {
			schema := strings.TrimSpace(source.Schema)
			if schema == "" {
				schema = "public"
			}
			if source.TLSCertificateID > 0 {
				certificate, exists := certificates[source.TLSCertificateID]
				if !exists {
					return nil, fmt.Errorf("PostgreSQL data source %q references missing TLS certificate %d", source.Name, source.TLSCertificateID)
				}
				if certificate.NotAfter > 0 && certificate.NotAfter < time.Now().Unix() {
					return nil, fmt.Errorf("PostgreSQL data source %q TLS certificate is expired", source.Name)
				}
				if strings.TrimSpace(certificate.KeyPath) != "" {
					sourceValue.CertPath = certificate.CertPath
					sourceValue.KeyPath = certificate.KeyPath
				}
				if strings.TrimSpace(sourceValue.CAPath) == "" {
					if strings.TrimSpace(certificate.CAPath) != "" {
						sourceValue.CAPath = certificate.CAPath
					} else if strings.TrimSpace(certificate.KeyPath) == "" {
						sourceValue.CAPath = certificate.CertPath
					}
				}
			}
			sslMode := strings.ToLower(strings.TrimSpace(source.PostgresSSLMode))
			if sslMode == "" {
				if sourceValue.CAPath != "" || sourceValue.CertPath != "" {
					sslMode = "verify-full"
				} else {
					sslMode = "disable"
				}
			}
			sourceValue.TLS = sslMode != "disable"
			sourceValue.SSLMode = sslMode
			sourceValue.Database = source.DBName
			sourceValue.Schema = schema
			sourceValue.URL = fmt.Sprintf("jdbc:postgresql://%s:%d/%s?currentSchema=%s&sslmode=%s",
				source.IP, source.Port, source.DBName, url.QueryEscape(schema), sslMode)
		} else {
			useSSL := "false"
			if strings.TrimSpace(source.CAPath) != "" {
				useSSL = "true"
			}
			sourceValue.Database = source.DBName
			sourceValue.Schema = source.DBName
			sourceValue.URL = fmt.Sprintf("jdbc:mysql://%s:%d/%s?useSSL=%s", source.IP, source.Port, source.DBName, useSSL)
		}
		databases[source.Name] = &Database{
			Name:   source.Name,
			Source: sourceValue,
			Tables: make(map[string]*Table),
		}
	}
	encryptorsBySource := make(map[int64]map[string]algorithm)
	encryptTables := make(map[int64]map[string]tableRule)
	maskAlgorithms := make(map[int64]map[string]algorithm)
	maskTables := make(map[int64]map[string]tableRule)
	encryptors := func(source int64) map[string]algorithm {
		if encryptorsBySource[source] == nil {
			encryptorsBySource[source] = make(map[string]algorithm)
		}
		return encryptorsBySource[source]
	}
	encTables := func(source int64) map[string]tableRule {
		if encryptTables[source] == nil {
			encryptTables[source] = make(map[string]tableRule)
		}
		return encryptTables[source]
	}
	masks := func(source int64) map[string]algorithm {
		if maskAlgorithms[source] == nil {
			maskAlgorithms[source] = make(map[string]algorithm)
		}
		return maskAlgorithms[source]
	}
	maskTablesFor := func(source int64) map[string]tableRule {
		if maskTables[source] == nil {
			maskTables[source] = make(map[string]tableRule)
		}
		return maskTables[source]
	}
	for _, strategy := range input.Strategies {
		if _, exists := sourceNames[strategy.DataSourceID]; !exists {
			continue
		}
		algo, exists := algorithms[strategy.AlgoID]
		if !exists {
			return nil, fmt.Errorf("strategy %d references unavailable algorithm %d", strategy.ID, strategy.AlgoID)
		}
		if algo.Type == 1 {
			encryptorName, err := addDataSafeEncryptor(encryptors(strategy.DataSourceID), algo)
			if err != nil {
				return nil, err
			}
			table := encTables(strategy.DataSourceID)[strategy.Table]
			if table.Columns == nil {
				table.Columns = make(map[string]columnRule)
			}
			column := table.Columns[strategy.Columns]
			column.Cipher = item{Name: strategy.Columns, Encryptor: encryptorName}
			if strings.Contains(strings.ToUpper(algo.Value), "LIKE") {
				// LIKE support is a query-only capability bound to the original
				// logical column. It does not add a @@@ physical or virtual column.
				column.Like = &item{Name: strategy.Columns, Encryptor: "like_encryptor_" + strconv.FormatInt(algo.ID, 10)}
			}
			table.Columns[strategy.Columns] = column
			encTables(strategy.DataSourceID)[strategy.Table] = table
		} else {
			name := "mask_" + strconv.FormatInt(strategy.ID, 10)
			properties, err := dataSafeMaskProperties(strategy, algo.Value)
			if err != nil {
				return nil, err
			}
			masks(strategy.DataSourceID)[name] = algorithm{Type: algo.Value, Props: properties}
			table := maskTablesFor(strategy.DataSourceID)[strategy.Table]
			if table.Columns == nil {
				table.Columns = make(map[string]columnRule)
			}
			column := table.Columns[strategy.Columns]
			column.Mask = name
			table.Columns[strategy.Columns] = column
			maskTablesFor(strategy.DataSourceID)[strategy.Table] = table
		}
	}
	for sourceID, name := range sourceNames {
		db := databases[name]
		if tables := encryptTables[sourceID]; len(tables) != 0 {
			if err := db.bind("!ENCRYPT", rule{Tables: tables, Encryptors: encryptorsBySource[sourceID]}); err != nil {
				return nil, err
			}
		}
		if tables := maskTables[sourceID]; len(tables) != 0 {
			if err := db.bind("!MASK", rule{Tables: tables, Masks: maskAlgorithms[sourceID]}); err != nil {
				return nil, err
			}
		}
	}
	snapshot := &Snapshot{DB: databases}
	settings := input.Settings
	port := settings.Port
	if port < 1 || port > 65535 {
		port = 3307
	}
	snapshot.Global.Props = map[string]string{
		"proxy-port":           strconv.Itoa(port),
		"proxy-server-version": settings.Version, "proxy-server-version-suffix": settings.Suffix,
	}
	if localCluster != nil {
		snapshot.Global.Cluster = *localCluster
	}
	snapshot.Global.Authority.Privilege.Type = "DATABASE_PERMITTED"
	clientAccess := make(map[string]ClientAccessPolicy, len(input.Apps))
	mappings := []string{"root@127.0.0.1=*"}
	snapshot.Global.Authority.Users = append(snapshot.Global.Authority.Users, struct {
		User, Password string
	}{"root@127.0.0.1", "root"})
	for _, app := range input.Apps {
		policy, err := parseClientAccessPolicy(app.WhiteList.String, app.BlackList.String)
		if err != nil {
			return nil, fmt.Errorf("application %q has invalid client IP access list: %w", app.Username, err)
		}
		clientAccess[app.Username] = policy
		var ids []int64
		if strings.TrimSpace(app.DataSourceIDsJSON.String) != "" {
			_ = json.Unmarshal([]byte(app.DataSourceIDsJSON.String), &ids)
		}
		if len(ids) == 0 && app.DataSourceID > 0 {
			ids = []int64{app.DataSourceID}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		seen := map[string]bool{}
		for _, id := range ids {
			if name := sourceNames[id]; name != "" && !seen[name] {
				mappings = append(mappings, app.Username+"@%="+name)
				seen[name] = true
			}
		}
		mappings = append(mappings, app.Username+"@%=information_schema", app.Username+"@%=mysql")
		snapshot.Global.Authority.Users = append(snapshot.Global.Authority.Users, struct {
			User, Password string
		}{app.Username, app.Password})
	}
	snapshot.Global.Authority.Privilege.Props = map[string]string{"user-database-mappings": strings.Join(mappings, ",")}
	snapshot.Global.Authority.ClientAccess = clientAccess
	if err := snapshot.validate(); err != nil {
		return nil, err
	}
	canonical := struct {
		Input   dataSafeRows
		Cluster Cluster
	}{input, Cluster{}}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(encoded)
	snapshot.Version = hex.EncodeToString(hash[:])
	return snapshot, nil
}

func dataSourceMaxPoolSize(configured int) int {
	raw := strings.TrimSpace(os.Getenv("JM_DATASOURCE_MAX_POOL_SIZE"))
	if raw != "" {
		size, err := strconv.Atoi(raw)
		if err == nil && size >= 1 && size <= 4096 {
			return size
		}
	}
	if configured >= 1 && configured <= 4096 {
		return configured
	}
	return 64
}

func addDataSafeEncryptor(target map[string]algorithm, source dataSafeAlgorithm) (string, error) {
	value := strings.ToUpper(source.Value)
	base := strings.TrimSuffix(value, "_LIKE")
	prefix := map[string]string{"AES": "aes", "SM4": "sm4", "SM4-A": "sm4", "RC4": "rc4"}[base]
	if prefix == "" {
		return "", fmt.Errorf("unsupported DataSafe algorithm %q", source.Value)
	}
	name := prefix + "_encryptor_" + strconv.FormatInt(source.ID, 10)
	var properties map[string]string
	switch base {
	case "AES":
		properties = map[string]string{"aes-key-value": source.Keys, "digest-algorithm-name": "SHA-1", "key-id": strconv.FormatInt(source.ID, 10)}
	case "SM4", "SM4-A":
		mode := "CBC"
		if base == "SM4-A" {
			mode = "ECB"
		}
		properties = map[string]string{"sm4-key": source.Keys, "sm4-iv": source.Keys, "sm4-mode": mode, "sm4-padding": "PKCS5Padding", "key-id": strconv.FormatInt(source.ID, 10)}
	case "RC4":
		properties = map[string]string{"rc4-key-value": source.Keys, "key-id": strconv.FormatInt(source.ID, 10)}
	}
	target[name] = algorithm{Type: value, Props: properties}
	if strings.HasSuffix(value, "_LIKE") {
		fixtureName := "like_encryptor_" + strconv.FormatInt(source.ID, 10)
		property := map[string]string{"AES": "aes-key-value", "SM4": "sm4-key", "RC4": "rc4-key-value"}[base]
		target[fixtureName] = algorithm{Type: base + ".ENCRYPT.LIKE.FIXTURE", Props: map[string]string{property: source.Keys, "digest-algorithm-name": "SHA-1"}}
	}
	return name, nil
}

func dataSafeMaskProperties(strategy dataSafeStrategy, maskType string) (map[string]string, error) {
	properties := map[string]string{"key-id": strconv.FormatInt(strategy.ID, 10), "replace-char": strategy.ReplaceChar}
	switch maskType {
	case "MD5":
		properties["salt"] = strategy.ReplaceChar
	case "KEEP_FIRST_N_LAST_M", "MASK_FIRST_N_LAST_M":
		properties["first-n"] = strconv.FormatInt(strategy.N, 10)
		properties["last-m"] = strconv.FormatInt(strategy.M, 10)
	case "KEEP_FROM_X_TO_Y", "MASK_FROM_X_TO_Y":
		properties["from-x"] = strconv.FormatInt(strategy.N, 10)
		properties["to-y"] = strconv.FormatInt(strategy.M, 10)
	case "MASK_BEFORE_SPECIAL_CHARS", "MASK_AFTER_SPECIAL_CHARS":
		properties["special-chars"] = strategy.SpecialChar
	default:
		return nil, fmt.Errorf("unsupported DataSafe mask %q", maskType)
	}
	return properties, nil
}

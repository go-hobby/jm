package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-hobby/jm/internal/crypto"
	"gopkg.in/yaml.v3"
)

type Cluster struct {
	Enabled      bool
	NodeID       string `yaml:"nodeId"`
	Redis        string
	ConfigSource string `yaml:"configSource"`
	DataSafeURL  string `yaml:"dataSafeUrl"`
}
type Global struct {
	Authority struct {
		Users []struct{ User, Password string }
		// ClientAccess is runtime-only policy loaded from the DataSafe
		// application table. File-based YAML accounts keep the legacy
		// unrestricted behavior.
		ClientAccess map[string]ClientAccessPolicy `yaml:"-" json:"-"`
		Privilege    struct {
			Type  string
			Props map[string]string
		}
	}
	Props   map[string]string
	Cluster Cluster
}
type Snapshot struct {
	Version string
	Global  Global
	DB      map[string]*Database
}
type Source struct {
	URL, Username, Password string
	Type                    string `yaml:"databaseType"`
	Max                     int    `yaml:"maxPoolSize"`
	Timeout                 int    `yaml:"connectionTimeoutMilliseconds"`
	Address                 string `yaml:"-"`
	Database                string `yaml:"-"`
	Schema                  string `yaml:"schema,omitempty"`
	TLS                     bool   `yaml:"-"`
	SSLMode                 string `yaml:"-"`
	CAPath                  string `yaml:"caPath"`
	CertPath                string `yaml:"clientCertPath"`
	KeyPath                 string `yaml:"clientKeyPath"`
	TLSVersion              string `yaml:"mysqlTLSVersion"`
}
type Database struct {
	MariaDB       bool
	Name          string
	Source        Source
	Tables        map[string]*Table
	AutoIncrement uint64
}
type Table struct {
	Columns  map[string]*Column
	Physical map[string]*Column
	Primary  []string
}
type Column struct {
	Name, Physical string
	Codec          *crypto.Codec
	Like           bool
	Mask           Mask
	MaskType       string
}
type algorithm struct {
	Type  string
	Props map[string]string
}
type item struct {
	Name      string
	Encryptor string `yaml:"encryptorName"`
}
type columnRule struct {
	Cipher   item
	Like     *item  `yaml:"likeQuery"`
	Assisted *item  `yaml:"assistedQuery"`
	Mask     string `yaml:"maskAlgorithm"`
}
type tableRule struct {
	Columns map[string]columnRule
}
type rule struct {
	Tables     map[string]tableRule
	Encryptors map[string]algorithm
	Masks      map[string]algorithm `yaml:"maskAlgorithms"`
}

func Load(dir string) (*Snapshot, error) {
	files, err := filepath.Glob(filepath.Join(dir, "database-encrypt-*.yaml"))
	if err != nil || len(files) == 0 {
		return nil, errors.New("no database-encrypt-*.yaml")
	}
	contents := make(map[string][]byte, len(files)+1)
	for _, path := range append([]string{filepath.Join(dir, "global.yaml")}, files...) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		contents[filepath.Base(path)] = data
	}
	return DecodeFiles(contents, nil)
}

// LoadBootstrap reads only the local global.yaml. DataSafe mode uses it to
// locate the control plane before the first remote configuration is fetched.
func LoadBootstrap(dir string) (*Global, error) {
	data, err := os.ReadFile(filepath.Join(dir, "global.yaml"))
	if err != nil {
		return nil, err
	}
	var global Global
	if err := yaml.Unmarshal(data, &global); err != nil {
		return nil, errors.New("invalid global.yaml")
	}
	return &global, nil
}

// DecodeFiles validates a complete snapshot without touching disk. The
// optional cluster overlay keeps node-local identity out of config published
// by DataSafe.
func DecodeFiles(contents map[string][]byte, cluster *Cluster) (*Snapshot, error) {
	s := &Snapshot{DB: make(map[string]*Database)}
	h := sha256.New()
	names := make([]string, 0, len(contents))
	for name := range contents {
		if name == "global.yaml" || (strings.HasPrefix(name, "database-encrypt-") && strings.HasSuffix(name, ".yaml")) {
			names = append(names, name)
		}
	}
	if len(names) < 2 {
		return nil, errors.New("snapshot requires global.yaml and at least one database file")
	}
	sort.Strings(names)
	globalData, ok := contents["global.yaml"]
	if !ok {
		return nil, errors.New("snapshot missing global.yaml")
	}
	if yaml.Unmarshal(globalData, &s.Global) != nil {
		return nil, errors.New("invalid global.yaml")
	}
	if cluster != nil {
		s.Global.Cluster = *cluster
	}
	// Cluster transport and node identity are deployment-local and must not
	// affect the shared business configuration revision.
	global := s.Global
	global.Cluster = Cluster{}
	if err := json.NewEncoder(h).Encode(global); err != nil {
		return nil, err
	}
	for _, name := range names {
		if name == "global.yaml" {
			continue
		}
		b := contents[name]
		fmt.Fprintf(h, "%s:%d:", name, len(b))
		h.Write(b)
		db, err := parseDatabase(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if s.DB[db.Name] != nil {
			return nil, errors.New("duplicate database")
		}
		s.DB[db.Name] = db
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	s.Version = fmt.Sprintf("%x", h.Sum(nil))
	return s, nil
}

func (s *Snapshot) validate() error {
	g := s.Global
	if len(g.Authority.Users) == 0 {
		return errors.New("missing users")
	}
	seen := map[string]bool{}
	for _, u := range g.Authority.Users {
		name, host, _ := strings.Cut(u.User, "@")
		if host == "" {
			host = "%"
		}
		id := name + "@" + host
		if name == "" || seen[id] || u.Password == "" {
			return errors.New("invalid or duplicate account")
		}
		seen[id] = true
	}
	switch g.Authority.Privilege.Type {
	case "ALL_PERMITTED":
	case "DATABASE_PERMITTED", "":
		if g.Authority.Privilege.Props["user-database-mappings"] == "" {
			return errors.New("missing user-database-mappings")
		}
	default:
		return errors.New("unsupported privilege type")
	}
	c := g.Cluster
	switch c.ConfigSource {
	case "", "file":
	case "datasafe":
		if strings.TrimSpace(c.DataSafeURL) == "" {
			return errors.New("datasafe source requires dataSafeUrl")
		}
	case "datasafe-db":
	default:
		return fmt.Errorf("unsupported config source %q", c.ConfigSource)
	}
	if c.Enabled && (c.Redis == "" || c.NodeID == "") {
		return errors.New("cluster requires nodeId and redis")
	}
	return nil
}

// Account resolves the most specific matching host before evaluating grants.
func (s *Snapshot) Account(user, ip string) (string, map[string]bool) {
	best := -1
	var password string
	for _, u := range s.Global.Authority.Users {
		name, host, _ := strings.Cut(u.User, "@")
		if name != user {
			continue
		}
		score := 0
		if host != "" && host != "%" {
			if host != ip {
				continue
			}
			score = 1
		}
		if score > best {
			password = u.Password
			best = score
		}
	}
	grants := map[string]bool{}
	if best < 0 {
		return "", grants
	}
	if policy, ok := s.Global.Authority.ClientAccess[user]; ok && !policy.Allows(ip) {
		return "", grants
	}
	p := s.Global.Authority.Privilege
	if p.Type == "ALL_PERMITTED" {
		grants["*"] = true
	}
	for _, entry := range strings.Split(p.Props["user-database-mappings"], ",") {
		who, db, ok := strings.Cut(strings.TrimSpace(entry), "=")
		name, host, _ := strings.Cut(who, "@")
		if ok && name == user && (host == ip || host == "%" || host == "") {
			grants[strings.TrimSpace(db)] = true
		}
	}
	return password, grants
}

func parseDatabase(b []byte) (*Database, error) {
	var d struct {
		Name    string            `yaml:"databaseName"`
		Type    string            `yaml:"databaseType"`
		Sources map[string]Source `yaml:"dataSources"`
		Rules   []yaml.Node
	}
	if yaml.Unmarshal(b, &d) != nil || d.Name == "" || len(d.Sources) != 1 || len(d.Rules) == 0 {
		return nil, errors.New("expected databaseName, one data source and tagged rules")
	}
	db := &Database{Name: d.Name, Tables: map[string]*Table{}}
	for _, src := range d.Sources {
		configuredSchema := firstSchema(src.Schema)
		u, e := url.Parse(strings.TrimPrefix(src.URL, "jdbc:"))
		if e != nil || u.Hostname() == "" || len(u.Path) < 2 || u.User != nil {
			return nil, errors.New("invalid JDBC URL")
		}
		databaseType, err := normalizeDatabaseType(d.Type, src.Type, u.Scheme)
		if err != nil {
			return nil, err
		}
		src.Type = databaseType
		port := u.Port()
		if port == "" && databaseType == "mysql" {
			port = "3306"
		} else if port == "" {
			port = "5432"
		}
		src.Address = net.JoinHostPort(u.Hostname(), port)
		databaseName := u.Path[1:]
		if databaseType == "mysql" {
			src.Database = databaseName
			src.Schema = databaseName
			src.TLS = queryBool(u.Query(), "useSSL") || queryBool(u.Query(), "requireSSL")
			if strings.TrimSpace(src.CAPath) != "" {
				src.TLS = true
			}
		} else {
			src.Database = databaseName
			src.Schema = firstSchema(queryValueFold(u.Query(), "currentSchema"))
			if src.Schema == "" {
				src.Schema = firstSchema(queryValueFold(u.Query(), "schema"))
			}
			if src.Schema == "" {
				src.Schema = configuredSchema
			}
			if src.Schema == "" {
				src.Schema = "public"
			}
			if caPath := strings.TrimSpace(queryValueFold(u.Query(), "sslrootcert")); caPath != "" && strings.TrimSpace(src.CAPath) == "" {
				src.CAPath = caPath
			}
			if certPath := strings.TrimSpace(queryValueFold(u.Query(), "sslcert")); certPath != "" && strings.TrimSpace(src.CertPath) == "" {
				src.CertPath = certPath
			}
			if keyPath := strings.TrimSpace(queryValueFold(u.Query(), "sslkey")); keyPath != "" && strings.TrimSpace(src.KeyPath) == "" {
				src.KeyPath = keyPath
			}
			src.SSLMode = strings.ToLower(strings.TrimSpace(queryValueFold(u.Query(), "sslmode")))
			if src.SSLMode == "" {
				if strings.TrimSpace(src.CAPath) != "" {
					src.SSLMode = "verify-full"
				} else if queryBool(u.Query(), "ssl") {
					src.SSLMode = "require"
				} else {
					src.SSLMode = "disable"
				}
			}
			switch src.SSLMode {
			case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
			default:
				return nil, fmt.Errorf("unsupported PostgreSQL sslmode %q", src.SSLMode)
			}
			src.TLS = src.SSLMode != "disable"
			if strings.TrimSpace(src.CAPath) != "" && (src.SSLMode == "disable" || src.SSLMode == "allow") {
				return nil, errors.New("PostgreSQL CA certificate requires TLS")
			}
		}
		if src.Max == 0 {
			src.Max = 64
		}
		if src.Timeout == 0 {
			src.Timeout = 5000
		}
		if src.Max < 1 || src.Max > 100000 || src.Timeout < 1 || src.Username == "" {
			return nil, errors.New("invalid source settings")
		}
		db.Source = src
	}
	seen := map[string]bool{}
	for _, n := range d.Rules {
		if seen[n.Tag] {
			return nil, errors.New("duplicate rule")
		}
		seen[n.Tag] = true
		if n.Tag == "!SINGLE" {
			continue
		}
		if n.Tag != "!ENCRYPT" && n.Tag != "!MASK" {
			return nil, fmt.Errorf("unsupported rule %q", n.Tag)
		}
		var r rule
		if n.Decode(&r) != nil || len(r.Tables) == 0 {
			return nil, errors.New("invalid rule")
		}
		if err := db.bind(n.Tag, r); err != nil {
			return nil, err
		}
	}
	return db, nil
}

func normalizeDatabaseType(values ...string) (string, error) {
	normalized := ""
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		current := ""
		switch value {
		case "mysql", "mariadb":
			current = "mysql"
		case "postgres", "postgresql", "pg", "pgx":
			current = "postgres"
		default:
			return "", fmt.Errorf("unsupported dialect %q", value)
		}
		if normalized != "" && normalized != current {
			return "", fmt.Errorf("conflicting database types %q and %q", normalized, value)
		}
		normalized = current
	}
	if normalized == "" {
		return "", errors.New("database type is required")
	}
	return normalized, nil
}

func queryValueFold(values url.Values, key string) string {
	for candidate, entries := range values {
		if !strings.EqualFold(candidate, key) || len(entries) == 0 {
			continue
		}
		return entries[0]
	}
	return ""
}

func queryBool(values url.Values, key string) bool {
	value := strings.ToLower(strings.TrimSpace(queryValueFold(values, key)))
	return value == "true" || value == "1" || value == "yes" || value == "required"
}

func firstSchema(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value, _, _ = strings.Cut(value, ",")
	return strings.TrimSpace(value)
}
func (db *Database) bind(tag string, r rule) error {
	for name, t := range r.Tables {
		name = strings.ToLower(name)
		tab := db.Tables[name]
		if tab == nil {
			tab = &Table{Columns: map[string]*Column{}, Physical: map[string]*Column{}}
			db.Tables[name] = tab
		}
		if name == "" || len(t.Columns) == 0 {
			return errors.New("empty table rule")
		}
		for logical, rule := range t.Columns {
			key := strings.ToLower(logical)
			c := tab.Columns[key]
			if c == nil {
				c = &Column{Name: logical, Physical: logical}
				tab.Columns[key] = c
			}
			var err error
			if tag == "!MASK" {
				if c.Mask != nil {
					return errors.New("duplicate mask")
				}
				maskAlgorithm := r.Masks[rule.Mask]
				c.Mask, err = mask(maskAlgorithm)
				c.MaskType = maskAlgorithm.Type
			} else {
				if c.Codec != nil || rule.Cipher.Name == "" || rule.Assisted != nil {
					return errors.New("invalid cipher or unsupported assistedQuery")
				}
				c.Physical = rule.Cipher.Name
				a := r.Encryptors[rule.Cipher.Encryptor]
				c.Codec, err = crypto.New(a.Type, a.Props)
				if err == nil && rule.Like != nil {
					fixture := r.Encryptors[rule.Like.Encryptor]
					base := strings.TrimSuffix(a.Type, "_LIKE")
					prop := map[string]string{"AES": "aes-key-value", "SM4": "sm4-key", "RC4": "rc4-key-value"}[base]
					likeName := strings.ToLower(rule.Like.Name)
					if !c.Codec.Like || (likeName != key && likeName != key+"@@@") || fixture.Type != base+".ENCRYPT.LIKE.FIXTURE" || fixture.Props[prop] != a.Props[prop] {
						return errors.New("invalid virtual LIKE mapping")
					}
					c.Like = true
				}
			}
			if err != nil {
				return fmt.Errorf("%s.%s: %w", name, logical, err)
			}
		}
		clear(tab.Physical)
		for _, c := range tab.Columns {
			k := strings.ToLower(c.Physical)
			if tab.Physical[k] != nil || (tab.Columns[k] != nil && tab.Columns[k] != c) {
				return errors.New("ambiguous column mapping")
			}
			tab.Physical[k] = c
		}
	}
	return nil
}

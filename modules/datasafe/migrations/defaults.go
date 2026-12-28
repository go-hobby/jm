package migrations

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

func seedDefaultData(db *gorm.DB) error {
	algorithms, err := defaultAlgorithms()
	if err != nil {
		return err
	}
	for index := range algorithms {
		if err := createDefaultIfMissing(db, &algorithms[index], int64(algorithms[index].ID)); err != nil {
			return err
		}
	}

	menus := defaultMenus()
	for index := range menus {
		if err := createDefaultIfMissing(db, &menus[index], int64(menus[index].ID)); err != nil {
			return err
		}
	}

	now := time.Now().Unix()
	roles := []rabcRole{
		{ID: 1, Name: "超级管理员", CreatedUnix: now},
		{ID: 2, Name: "普通管理员", CreatedUnix: now},
	}
	for index := range roles {
		if err := createDefaultIfMissing(db, &roles[index], int64(roles[index].ID)); err != nil {
			return err
		}
	}

	permissions := []rabcPermission{
		{
			ID:          1,
			RoleID:      1,
			MenuIDs:     "1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,21,22,23,24,25,26,27,28,29,30,31,32,33,34,35,36,37,38,39,40,41,42",
			CreatedUnix: 1704081600,
		},
		{
			ID:          2,
			RoleID:      2,
			MenuIDs:     "1,2,32,8,9,10,3,16,15,17,4,33,19,18,5,35,34,21,20,6,23,22,24,38,39,40,41,42",
			CreatedUnix: 1704081600,
		},
	}
	for index := range permissions {
		if err := createDefaultIfMissing(db, &permissions[index], int64(permissions[index].ID)); err != nil {
			return err
		}
	}

	admin := ssUser{
		ID:          1,
		Username:    "admin",
		RealName:    "系统管理员",
		Password:    "e10adc3949ba59abbe56e057f20f883e",
		CreatedUnix: now,
		UpdatedUnix: now,
		UserRole:    1,
		Status:      1,
	}
	return createDefaultIfMissing(db, &admin, int64(admin.ID))
}

func createDefaultIfMissing[T any](db *gorm.DB, row *T, id int64) error {
	var count int64
	if err := db.Model(new(T)).Where("id = ?", id).Count(&count).Error; err != nil {
		return fmt.Errorf("check default row %T id=%d: %w", row, id, err)
	}
	if count > 0 {
		return nil
	}
	if err := db.Create(row).Error; err != nil {
		return fmt.Errorf("create default row %T id=%d: %w", row, id, err)
	}
	return nil
}

func seedBackupMenusAndPermissions(db *gorm.DB) error {
	menus := defaultMenus()
	for index := range menus {
		if menus[index].ID < 38 {
			continue
		}
		if err := createDefaultIfMissing(db, &menus[index], menus[index].ID); err != nil {
			return err
		}
	}

	var permissions []rabcPermission
	if err := db.Where("role_id IN ?", []int64{1, 2}).Find(&permissions).Error; err != nil {
		return fmt.Errorf("load default role permissions: %w", err)
	}
	for index := range permissions {
		menuIDs := strings.Split(permissions[index].MenuIDs, ",")
		seen := make(map[int64]struct{}, len(menuIDs)+5)
		ordered := make([]int64, 0, len(menuIDs)+5)
		for _, value := range menuIDs {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				continue
			}
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			ordered = append(ordered, id)
		}
		for id := int64(38); id <= 42; id++ {
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			ordered = append(ordered, id)
		}
		parts := make([]string, 0, len(ordered))
		for _, id := range ordered {
			parts = append(parts, strconv.FormatInt(id, 10))
		}
		permissions[index].MenuIDs = strings.Join(parts, ",")
		if err := db.Model(&rabcPermission{}).
			Where("id = ?", permissions[index].ID).
			Update("menu_ids", permissions[index].MenuIDs).Error; err != nil {
			return fmt.Errorf("update role %d backup permissions: %w", permissions[index].RoleID, err)
		}
	}
	return nil
}

func seedProxyRuntimeSetting(db *gorm.DB) error {
	var count int64
	if err := db.Model(&cnfProxySetting{}).Where("id = ?", 1).Count(&count).Error; err != nil {
		return fmt.Errorf("check default proxy runtime settings: %w", err)
	}
	if count > 0 {
		return nil
	}
	now := time.Now().Unix()
	setting := map[string]any{
		"id":                          1,
		"sql_show":                    0,
		"system_log_level":            "ERROR",
		"command_executor_size":       0,
		"proxy_server_version":        "8.0.33",
		"proxy_server_version_suffix": "DataSafe 2.0.0",
		"created_at":                  now,
		"updated_at":                  now,
	}
	if err := db.Table("cnf_proxy_setting").Create(setting).Error; err != nil {
		return fmt.Errorf("create default proxy runtime settings: %w", err)
	}
	return nil
}

func seedProxyRuntimeSettingsMenusAndPermissions(db *gorm.DB) error {
	for _, menu := range defaultMenus() {
		if menu.ID < 43 {
			continue
		}
		if err := createDefaultIfMissing(db, &menu, menu.ID); err != nil {
			return err
		}
	}

	var permissions []rabcPermission
	if err := db.Where("role_id IN ?", []int64{1, 2}).Find(&permissions).Error; err != nil {
		return fmt.Errorf("load role permissions for proxy runtime settings: %w", err)
	}
	for index := range permissions {
		menuIDs := strings.Split(permissions[index].MenuIDs, ",")
		seen := make(map[int64]struct{}, len(menuIDs)+2)
		ordered := make([]int64, 0, len(menuIDs)+2)
		for _, value := range menuIDs {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				continue
			}
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			ordered = append(ordered, id)
		}
		for _, id := range []int64{43, 44} {
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			ordered = append(ordered, id)
		}
		parts := make([]string, 0, len(ordered))
		for _, id := range ordered {
			parts = append(parts, strconv.FormatInt(id, 10))
		}
		permissions[index].MenuIDs = strings.Join(parts, ",")
		if err := db.Model(&rabcPermission{}).
			Where("id = ?", permissions[index].ID).
			Update("menu_ids", permissions[index].MenuIDs).Error; err != nil {
			return fmt.Errorf("update role %d proxy runtime settings permissions: %w", permissions[index].RoleID, err)
		}
	}
	return nil
}

func seedSQLAuditMenuAndPermissions(db *gorm.DB) error {
	for _, menu := range defaultMenus() {
		if menu.ID != 45 {
			continue
		}
		if err := createDefaultIfMissing(db, &menu, menu.ID); err != nil {
			return err
		}
	}
	var permissions []rabcPermission
	if err := db.Where("role_id IN ?", []int64{1, 2}).Find(&permissions).Error; err != nil {
		return fmt.Errorf("load role permissions for SQL audit: %w", err)
	}
	for index := range permissions {
		seen := make(map[int64]bool)
		var ordered []int64
		for _, value := range strings.Split(permissions[index].MenuIDs, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err == nil && id > 0 && !seen[id] {
				seen[id] = true
				ordered = append(ordered, id)
			}
		}
		if !seen[45] {
			ordered = append(ordered, 45)
		}
		parts := make([]string, len(ordered))
		for i, id := range ordered {
			parts[i] = strconv.FormatInt(id, 10)
		}
		if err := db.Model(&rabcPermission{}).Where("id = ?", permissions[index].ID).
			Update("menu_ids", strings.Join(parts, ",")).Error; err != nil {
			return fmt.Errorf("update SQL audit permission: %w", err)
		}
	}
	return nil
}

func seedSQLAuditExecPermission(db *gorm.DB) error {
	for _, menu := range defaultMenus() {
		if menu.ID != 46 {
			continue
		}
		if err := createDefaultIfMissing(db, &menu, menu.ID); err != nil {
			return err
		}
	}

	var permission rabcPermission
	if err := db.Where("role_id = ?", 1).First(&permission).Error; err != nil {
		return fmt.Errorf("load super administrator permission for SQL execution: %w", err)
	}
	parts := make([]string, 0)
	exists := false
	for _, value := range strings.Split(permission.MenuIDs, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if id == 46 {
			exists = true
		}
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	if !exists {
		parts = append(parts, "46")
	}
	if err := db.Model(&rabcPermission{}).Where("id = ?", permission.ID).
		Update("menu_ids", strings.Join(parts, ",")).Error; err != nil {
		return fmt.Errorf("grant SQL execution permission to super administrator: %w", err)
	}
	return nil
}

func seedServiceRestartPermission(db *gorm.DB) error {
	for _, menu := range defaultMenus() {
		if menu.ID != 47 {
			continue
		}
		if err := createDefaultIfMissing(db, &menu, menu.ID); err != nil {
			return err
		}
	}
	var permissions []rabcPermission
	if err := db.Where("role_id IN ?", []int64{1, 2}).Find(&permissions).Error; err != nil {
		return fmt.Errorf("load role permissions for service restart: %w", err)
	}
	for index := range permissions {
		seen := make(map[int64]bool)
		parts := make([]string, 0)
		for _, value := range strings.Split(permissions[index].MenuIDs, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			parts = append(parts, strconv.FormatInt(id, 10))
		}
		if !seen[47] {
			parts = append(parts, "47")
		}
		if err := db.Model(&rabcPermission{}).Where("id = ?", permissions[index].ID).
			Update("menu_ids", strings.Join(parts, ",")).Error; err != nil {
			return fmt.Errorf("grant service restart permission to role %d: %w", permissions[index].RoleID, err)
		}
	}
	return nil
}

func seedProxyTLSConfiguration(db *gorm.DB) error {
	if err := db.AutoMigrate(&cnfTLSCertificate{}, &cnfTLSSetting{}); err != nil {
		return fmt.Errorf("create proxy TLS configuration tables: %w", err)
	}
	var settingCount int64
	if err := db.Model(&cnfTLSSetting{}).Where("id = ?", 1).Count(&settingCount).Error; err != nil {
		return err
	}
	if settingCount == 0 {
		if err := db.Create(&cnfTLSSetting{
			ID: 1, FrontendConfigured: 1, FrontendMinVersion: "TLSv1.2",
			UpdatedAt: time.Now().Unix(),
		}).Error; err != nil {
			return fmt.Errorf("create default TLS setting: %w", err)
		}
	}
	if err := db.Model(&cnfTLSSetting{}).Where("id = ? AND (frontend_min_version IS NULL OR frontend_min_version = '')", 1).
		UpdateColumn("frontend_min_version", "TLSv1.2").Error; err != nil {
		return err
	}
	for _, menu := range defaultMenus() {
		if menu.ID < 48 || menu.ID > 51 {
			continue
		}
		if err := createDefaultIfMissing(db, &menu, menu.ID); err != nil {
			return err
		}
	}
	var permissions []rabcPermission
	if err := db.Where("role_id IN ?", []int64{1, 2}).Find(&permissions).Error; err != nil {
		return fmt.Errorf("load role permissions for proxy TLS configuration: %w", err)
	}
	for index := range permissions {
		seen := make(map[int64]bool)
		parts := make([]string, 0)
		for _, value := range strings.Split(permissions[index].MenuIDs, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			parts = append(parts, strconv.FormatInt(id, 10))
		}
		for _, id := range []int64{48, 49, 50, 51} {
			if !seen[id] {
				parts = append(parts, strconv.FormatInt(id, 10))
			}
		}
		if err := db.Model(&rabcPermission{}).Where("id = ?", permissions[index].ID).
			Update("menu_ids", strings.Join(parts, ",")).Error; err != nil {
			return fmt.Errorf("grant proxy TLS configuration permissions to role %d: %w", permissions[index].RoleID, err)
		}
	}
	return nil
}

func seedTLSCertificateDetailPermission(db *gorm.DB) error {
	var detailMenu rabcMenu
	for _, menu := range defaultMenus() {
		if menu.ID == 52 {
			detailMenu = menu
			break
		}
	}
	if detailMenu.ID == 0 {
		return fmt.Errorf("TLS certificate detail menu definition is missing")
	}
	if err := createDefaultIfMissing(db, &detailMenu, detailMenu.ID); err != nil {
		return err
	}
	var permissions []rabcPermission
	if err := db.Where("role_id IN ?", []int64{1, 2}).Find(&permissions).Error; err != nil {
		return fmt.Errorf("load role permissions for TLS certificate download: %w", err)
	}
	for index := range permissions {
		seen := make(map[int64]bool)
		parts := make([]string, 0)
		for _, value := range strings.Split(permissions[index].MenuIDs, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil || id <= 0 || seen[id] {
				continue
			}
			seen[id] = true
			parts = append(parts, strconv.FormatInt(id, 10))
		}
		if !seen[detailMenu.ID] {
			parts = append(parts, strconv.FormatInt(detailMenu.ID, 10))
		}
		if err := db.Model(&rabcPermission{}).Where("id = ?", permissions[index].ID).
			Update("menu_ids", strings.Join(parts, ",")).Error; err != nil {
			return fmt.Errorf("grant TLS certificate download permission to role %d: %w", permissions[index].RoleID, err)
		}
	}
	return nil
}

func defaultAlgorithms() ([]cnfAlgo, error) {
	rows := []cnfAlgo{
		defaultAlgorithm(1, "AES算法", "AES", 1, 2),
		defaultAlgorithm(2, "国密SM4算法", "SM4", 1, 2),
		defaultAlgorithm(3, "国密SM4-A算法", "SM4-A", 1, 2),
		defaultAlgorithm(4, "RC4算法", "RC4", 1, 2),
		defaultAlgorithm(5, "AES算法(支持模糊)", "AES_LIKE", 1, 1),
		defaultAlgorithm(6, "国密SM4算法(支持模糊)", "SM4_LIKE", 1, 1),
		defaultAlgorithm(7, "RC4算法(支持模糊)", "RC4_LIKE", 1, 1),
		defaultAlgorithm(8, "MD5脱敏", "MD5", 2, 2),
		defaultAlgorithm(9, "保留前 n 后 m 数据脱敏算法", "KEEP_FIRST_N_LAST_M", 2, 1),
		defaultAlgorithm(10, "保留自 x 至 y 数据脱敏算法", "KEEP_FROM_X_TO_Y", 2, 2),
		defaultAlgorithm(11, "遮盖前 n 后 m 数据脱敏算法", "MASK_FIRST_N_LAST_M", 2, 1),
		defaultAlgorithm(12, "遮盖自 x 至 y 数据脱敏算法", "MASK_FROM_X_TO_Y", 2, 1),
		defaultAlgorithm(13, "特殊字符前遮盖数据脱敏算法", "MASK_BEFORE_SPECIAL_CHARS", 2, 1),
		defaultAlgorithm(14, "特殊字符后遮盖数据脱敏算法", "MASK_AFTER_SPECIAL_CHARS", 2, 1),
	}
	for index := range rows {
		if rows[index].Type != 1 {
			continue
		}
		key, err := newDefaultAlgorithmKey()
		if err != nil {
			return nil, fmt.Errorf("generate default algorithm key for %s: %w", rows[index].Value, err)
		}
		rows[index].Keys = key
	}
	return rows, nil
}

func defaultAlgorithm(id int64, name, value string, algorithmType, isSupport int8) cnfAlgo {
	return cnfAlgo{
		ID:          id,
		Name:        name,
		Value:       value,
		CreatedUnix: 1719909523,
		UpdatedUnix: 1719909523,
		IsSupport:   isSupport,
		Type:        algorithmType,
		Default:     1,
		Achieve:     1,
	}
}

func newDefaultAlgorithmKey() (string, error) {
	const letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"
	key := make([]byte, 16)
	limit := big.NewInt(int64(len(letters)))
	for index := range key {
		value, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		key[index] = letters[value.Int64()]
	}
	return string(key), nil
}

func defaultMenus() []rabcMenu {
	return []rabcMenu{
		defaultMenu(1, "安全总览", 0, "/dashboard", "/admin/dashboard", 1, "GET", 1),
		defaultMenu(2, "数据源管理", 0, "/dataSource", "/admin/dataSource", 2, "GET", 1),
		defaultMenu(3, "算法字典", 0, "/algDict", "/admin/algorithm", 3, "GET", 1),
		defaultMenu(4, "加解密策略", 0, "/enDeStrate", "/admin/strategy", 4, "GET", 1),
		defaultMenu(5, "全量加解密", 0, "/fullEnDe", "/admin/task", 5, "GET", 1),
		defaultMenu(6, "应用管理", 0, "/shardingSphere", "/admin/sphere", 9, "GET", 1),
		defaultMenu(7, "用户管理", 0, "/user", "/admin/users", 10, "GET", 1),
		defaultMenu(8, "编辑", 2, "/dataSource", "/admin/dataSource", 22, "PUT", 0),
		defaultMenu(9, "新增", 2, "/dataSource", "/admin/dataSource", 21, "POST", 0),
		defaultMenu(10, "删除", 2, "/dataSource", "/admin/dataSource", 23, "DELETE", 0),
		defaultMenu(11, "角色管理", 0, "/role", "/admin/role", 11, "GET", 1),
		defaultMenu(12, "新增", 11, "/role", "/admin/role", 21, "POST", 0),
		defaultMenu(13, "编辑", 11, "/role", "/admin/role", 22, "PUT", 0),
		defaultMenu(14, "删除", 11, "/role", "/admin/role", 23, "DELETE", 0),
		defaultMenu(15, "新增", 3, "/algDict", "/admin/algorithm", 21, "POST", 0),
		defaultMenu(16, "编辑", 3, "/algDict", "/admin/algorithm", 22, "PUT", 0),
		defaultMenu(17, "删除", 3, "/algDict", "/admin/algorithm", 23, "DELETE", 0),
		defaultMenu(18, "新增", 4, "/enDeStrate", "/admin/strategy", 21, "POST", 0),
		defaultMenu(19, "删除", 4, "/enDeStrate", "/admin/strategy", 23, "DELETE", 0),
		defaultMenu(20, "新增", 5, "/fullEnDe", "/admin/task", 21, "POST", 0),
		defaultMenu(21, "删除", 5, "/fullEnDe", "/admin/task", 24, "DELETE", 0),
		defaultMenu(22, "新增", 6, "/shardingSphere", "/admin/sphere", 21, "POST", 0),
		defaultMenu(23, "编辑", 6, "/shardingSphere", "/admin/sphere", 22, "PUT", 0),
		defaultMenu(24, "删除", 6, "/shardingSphere", "/admin/sphere", 23, "DELETE", 0),
		defaultMenu(25, "新增", 7, "/user", "/admin/users", 21, "POST", 0),
		defaultMenu(26, "编辑", 7, "/user", "/admin/users", 22, "PUT", 0),
		defaultMenu(27, "删除", 7, "/user", "/admin/users", 23, "DELETE", 0),
		defaultMenu(28, "权限列表", 11, "/role", "/admin/menu", 24, "GET", 0),
		defaultMenu(29, "角色详情", 11, "/role", "/admin/role/details", 25, "GET", 0),
		defaultMenu(30, "角色下拉框", 999, "/role", "/admin/role/select", 11, "GET", 0),
		defaultMenu(31, "授权管理", 0, "/license", "/admin/license", 12, "GET", 1),
		defaultMenu(32, "连接测试", 2, "/dataSource", "/admin/dataSource/test", 24, "POST", 0),
		defaultMenu(33, "编辑", 4, "/enDeStrate", "/admin/strategy", 22, "PUT", 0),
		defaultMenu(34, "任务详情", 5, "/fullEnDe", "/admin/task/details", 22, "GET", 0),
		defaultMenu(35, "任务执行", 5, "/fullEnDe", "/admin/task/exec", 23, "POST", 0),
		defaultMenu(36, "授权确认", 31, "/license", "/admin/license", 21, "POST", 0),
		defaultMenu(37, "授权二维码", 31, "/fullEnDe", "/admin/qrcode", 22, "GET", 0),
		defaultMenu(38, "数据备份", 0, "/backup", "/admin/backup", 6, "GET", 1),
		defaultMenu(39, "定时备份设置", 38, "/backup", "/admin/backup/schedule", 21, "PUT", 0),
		defaultMenu(40, "立即备份", 38, "/backup", "/admin/backup/run", 22, "POST", 0),
		defaultMenu(41, "一键恢复", 38, "/backup", "/admin/backup/restore", 23, "POST", 0),
		defaultMenu(42, "删除备份", 38, "/backup", "/admin/backup", 24, "DELETE", 0),
		defaultMenu(43, "运行设置", 0, "/runtimeSettings", "/admin/proxy-settings", 8, "GET", 1),
		defaultMenu(44, "修改运行设置", 43, "/runtimeSettings", "/admin/proxy-settings", 21, "PUT", 0),
		defaultMenu(45, "SQL执行记录", 0, "/sqlAudit", "/admin/sqlAudit", 7, "GET", 1),
		defaultMenu(46, "执行SQL", 45, "/sqlAudit", "/admin/sqlAudit/exec", 21, "POST", 0),
		defaultMenu(47, "重启服务", 43, "/runtimeSettings", "/admin/service/restart", 22, "POST", 0),
		defaultMenu(48, "证书与 TLS", 0, "/tlsCertificates", "/admin/tls", 13, "GET", 1),
		defaultMenu(49, "生成或上传证书", 48, "/tlsCertificates", "/admin/tls/certificates", 21, "POST", 0),
		defaultMenu(50, "切换或指定证书", 48, "/tlsCertificates", "/admin/tls/settings", 22, "PUT", 0),
		defaultMenu(51, "删除证书", 48, "/tlsCertificates", "/admin/tls/certificates", 23, "DELETE", 0),
		defaultMenu(52, "下载证书", 48, "/tlsCertificates", "/admin/tls/certificates/detail", 24, "GET", 0),
	}
}

func defaultMenu(id int64, name string, parent int64, path, url string, order int64, method string, isMenu int8) rabcMenu {
	return rabcMenu{
		ID:     id,
		Name:   name,
		Parent: parent,
		Path:   path,
		URL:    url,
		Order:  order,
		Method: method,
		IsMenu: isMenu,
	}
}

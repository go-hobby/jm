package authorization

import (
	"testing"

	"data-safe/app/global/variable"
	"data-safe/app/model"
	cache "data-safe/utils/cache"
)

func TestSuperAdminBypassesMenuPermissionCache(t *testing.T) {
	previous := variable.Cache
	variable.Cache = nil
	t.Cleanup(func() { variable.Cache = previous })

	if err := auth(model.SuperAdminRoleID, "DELETE", "/admin/future-endpoint"); err != nil {
		t.Fatalf("super administrator was denied: %v", err)
	}
}

func TestOrdinaryAdministratorStillUsesMenuPermissions(t *testing.T) {
	previous := variable.Cache
	variable.Cache = cache.NewCache()
	t.Cleanup(func() { variable.Cache = previous })
	variable.Cache.Set(variable.RoleCacheKey+"2", []*model.RabcMenu{
		{Method: "GET", Url: "/admin/tls"},
	})

	if err := auth(2, "GET", "/admin/tls"); err != nil {
		t.Fatalf("allowed ordinary administrator request failed: %v", err)
	}
	if err := auth(2, "GET", "/admin/tls/certificates/detail"); err == nil {
		t.Fatal("ordinary administrator unexpectedly bypassed menu permissions")
	}
}

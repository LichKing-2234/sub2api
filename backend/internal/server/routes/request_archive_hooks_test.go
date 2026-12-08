//go:build unit

package routes

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestForkRequestArchiveHooksArePresent guards the fork-only request archive
// hooks in upstream files. A rebase that drops one of these lines while
// resolving a conflict would silently stop archiving; this test makes it loud.
func TestForkRequestArchiveHooksArePresent(t *testing.T) {
	hooks := []struct {
		file  string
		lines []string
	}{
		{"../router.go", []string{
			"routes.RegisterRequestArchive(r, v1, h, adminAuth, auditLog, stepUpAuth, settingService, panelRateLimiter)",
		}},
		{"../../handler/openai_gateway_handler.go", []string{
			"requestArchiveWSTurn(c, 1, firstMessage)",
			"requestArchiveWSTurn(c, turn, payload)",
		}},
		{"../../../../frontend/src/views/admin/BackupView.vue", []string{
			"<RequestArchiveSettings />",
			"import RequestArchiveSettings from '@/components/admin/RequestArchiveSettings.vue'",
		}},
	}
	for _, hook := range hooks {
		data, err := os.ReadFile(hook.file)
		if os.IsNotExist(err) && strings.HasSuffix(hook.file, ".vue") {
			continue // backend-only checkout
		}
		require.NoError(t, err)
		for _, line := range hook.lines {
			require.Contains(t, string(data), line, "fork-only request archive hook missing in %s", hook.file)
		}
	}
	// The registration must precede the gateway routes: r.Use only applies to
	// routes registered after it.
	router, err := os.ReadFile("../router.go")
	require.NoError(t, err)
	src := string(router)
	require.Less(t, strings.Index(src, "routes.RegisterRequestArchive("), strings.Index(src, "routes.RegisterGatewayRoutes("))
	require.Less(t, strings.Index(src, "routes.RegisterRequestArchive("), strings.Index(src, "routes.RegisterKiroNativeRoutes("))
}

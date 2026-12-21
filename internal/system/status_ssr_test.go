package system_test

import (
	"context"
	"testing"

	"github.com/RohitLad/goku/internal/config"
	"github.com/RohitLad/goku/internal/system"
)

func TestSystemStatusReportsDisabledSSR(t *testing.T) {
	cfg := config.Default()
	app := &config.App{Name: "demo", Repo: "r", Services: []string{"scheduler"}}
	status := system.SystemStatus(context.Background(), cfg, app)
	if status[config.ServiceSSR] != "disabled" {
		t.Fatalf("ssr status = %q", status[config.ServiceSSR])
	}
	if status[config.ServiceScheduler] != "cron" {
		t.Fatalf("scheduler status = %q", status[config.ServiceScheduler])
	}
}

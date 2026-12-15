package datasource

import (
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/robfig/cron/v3"
	"testing"
	"time"
)

func TestWecomDailyScheduleAndErrorRecovery(t *testing.T) {
	expression := "CRON_TZ=Asia/Shanghai 0 0 1 * * *"
	parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	schedule, err := parser.Parse(expression)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	want := time.Date(2026, 10, 20, 17, 0, 0, 0, time.UTC)
	if next := schedule.Next(now); !next.Equal(want) {
		t.Fatalf("next %v want %v", next, want)
	}
	for _, status := range []string{types.DataSourceStatusActive, types.DataSourceStatusError} {
		if !scheduledSourceEnabled(&types.DataSource{Type: types.ConnectorTypeWecomDriveIM, Status: status}) {
			t.Fatal("failed runs must retain next schedule")
		}
	}
	if scheduledSourceEnabled(&types.DataSource{Type: types.ConnectorTypeWecomDriveIM, Status: types.DataSourceStatusPaused}) {
		t.Fatal("paused source scheduled")
	}
	if ValidateSchedule("invalid") == nil {
		t.Fatal("invalid schedule accepted")
	}
}

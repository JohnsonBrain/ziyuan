package storage

import (
	"path/filepath"
	"testing"
)

func TestDownloadSettingsSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.db")
	db, err := InitDB(path, "")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := db.GetSettings()
	if err != nil || settings.MinFreeDiskGB != 1 {
		t.Fatalf("initial disk threshold = %d, err = %v", settings.MinFreeDiskGB, err)
	}
	settings.MinFreeDiskGB = 0
	settings.MaxDownloadSpeedMB = 0.003125
	if err := db.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	db.Close()
	reopened, err := InitDB(path, "")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.MinFreeDiskGB != 0 || got.MaxDownloadSpeedMB != settings.MaxDownloadSpeedMB {
		t.Fatalf("after restart: threshold=%d speed=%g", got.MinFreeDiskGB, got.MaxDownloadSpeedMB)
	}
}

package storage

import (
	"fmt"
	"path/filepath"
	"testing"

	"ziyuan-backend/internal/model"
)

func BenchmarkTempFolderLookup(b *testing.B) {
	db, err := InitDB(filepath.Join(b.TempDir(), "bench.db"), "")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	var tasks []*model.DownloadTask
	for i := range 300 {
		id := fmt.Sprintf("task-%03d", i)
		tasks = append(tasks, &model.DownloadTask{ID: id, TempDir: filepath.Join(".temp", id), Status: model.StatusPaused})
	}
	if err := db.BatchSaveTasks(tasks); err != nil {
		b.Fatal(err)
	}
	b.Run("per-folder", func(b *testing.B) {
		for b.Loop() {
			for _, task := range tasks {
				got, err := db.GetTaskByID(task.ID)
				if err != nil || got.Status == model.StatusCompleted {
					b.Fatal("missing task", err)
				}
			}
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		for b.Loop() {
			names, err := db.UnfinishedTempFolders()
			if err != nil {
				b.Fatal(err)
			}
			for _, task := range tasks {
				if !names[task.ID] {
					b.Fatal("missing task")
				}
			}
		}
	})
}

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnvHandlesUnmatchedQuotesAndPreservesOverrides(t *testing.T) {
	keys := []string{"ZIYUAN_TEST_ENV_SINGLE", "ZIYUAN_TEST_ENV_DOUBLE", "ZIYUAN_TEST_ENV_QUOTED", "ZIYUAN_TEST_ENV_EMPTY", "ZIYUAN_TEST_ENV_OVERRIDE"}
	type priorValue struct {
		value string
		set   bool
	}
	prior := make(map[string]priorValue, len(keys))
	for _, key := range keys {
		value, set := os.LookupEnv(key)
		prior[key] = priorValue{value: value, set: set}
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for key, value := range prior {
			var err error
			if value.set {
				err = os.Setenv(key, value.value)
			} else {
				err = os.Unsetenv(key)
			}
			if err != nil {
				t.Errorf("restore environment variable %s: %v", key, err)
			}
		}
	})
	_ = os.Setenv("ZIYUAN_TEST_ENV_OVERRIDE", "host")
	_ = os.Setenv("ZIYUAN_TEST_ENV_EMPTY", "")
	path := filepath.Join(t.TempDir(), ".env")
	content := "ZIYUAN_TEST_ENV_SINGLE='\nZIYUAN_TEST_ENV_DOUBLE=\"\nZIYUAN_TEST_ENV_QUOTED='configured'\nZIYUAN_TEST_ENV_EMPTY=overwritten\nZIYUAN_TEST_ENV_OVERRIDE=file\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	loadDotEnv(path)
	expected := []string{"'", "\"", "configured", "", "host"}
	for i, key := range keys {
		if got := os.Getenv(key); got != expected[i] {
			t.Errorf("%s = %q, want %q", key, got, expected[i])
		}
	}
}

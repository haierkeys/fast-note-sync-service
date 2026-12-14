package local_fs

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalFS_SendFile(t *testing.T) {
	// Setup temporary directory
	tempDir := t.TempDir()

	// Create LocalFS client
	client, err := NewClient(&Config{
		SavePath: tempDir,
	})
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Prepare data
	filename := "test_file.txt"
	content := "hello world"
	modTime := time.Date(2023, 10, 1, 12, 0, 0, 0, time.UTC)
	reader := strings.NewReader(content)

	// Call SendFile
	savedPath, err := client.SendFile(filename, reader, "text/plain", modTime)
	if err != nil {
		t.Fatalf("SendFile failed: %v", err)
	}

	// Verify file existence
	if _, err := os.Stat(savedPath); os.IsNotExist(err) {
		t.Fatalf("File not found at %s", savedPath)
	}

	// Verify content
	savedContent, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("Failed to read saved file: %v", err)
	}
	if string(savedContent) != content {
		t.Errorf("Content mismatch: expected %s, got %s", content, string(savedContent))
	}

	// Verify modification time
	fileInfo, err := os.Stat(savedPath)
	if err != nil {
		t.Fatalf("Failed to stat saved file: %v", err)
	}
	// Allow small difference due to filesystem precision/delays, but here we set explicit time
	// Windows/Linux precision differs, but usually it should be close enough or exact
	if !fileInfo.ModTime().Equal(modTime) {
		// Some filesystems might have different precision, check difference
		diff := fileInfo.ModTime().Sub(modTime)
		if diff < -time.Second || diff > time.Second {
			t.Errorf("ModTime mismatch: expected %v, got %v (diff %v)", modTime, fileInfo.ModTime(), diff)
		}
	}
}

func TestLocalFS_SendContent(t *testing.T) {
	// Setup temporary directory
	tempDir := t.TempDir()

	// Create LocalFS client
	client, err := NewClient(&Config{
		SavePath: tempDir,
	})
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Prepare data
	// Test with a subdirectory to ensure SendContent creates directories
	filename := "subdir/test_content.txt"
	content := []byte("hello content")
	modTime := time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC)

	// Call SendContent
	savedPath, err := client.SendContent(filename, content, modTime)
	if err != nil {
		t.Fatalf("SendContent failed: %v", err)
	}

	// Verify file existence
	if _, err := os.Stat(savedPath); os.IsNotExist(err) {
		t.Fatalf("File not found at %s", savedPath)
	}

	// Verify content
	savedContent, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("Failed to read saved file: %v", err)
	}
	if !bytes.Equal(savedContent, content) {
		t.Errorf("Content mismatch: expected %s, got %s", content, string(savedContent))
	}

	// Verify modification time
	fileInfo, err := os.Stat(savedPath)
	if err != nil {
		t.Fatalf("Failed to stat saved file: %v", err)
	}
	if !fileInfo.ModTime().Equal(modTime) {
		diff := fileInfo.ModTime().Sub(modTime)
		if diff < -time.Second || diff > time.Second {
			t.Errorf("ModTime mismatch: expected %v, got %v (diff %v)", modTime, fileInfo.ModTime(), diff)
		}
	}
}

func TestLocalFS_PathTraversalRejected(t *testing.T) {
	baseParent := t.TempDir()
	saveDir := filepath.Join(baseParent, "uploads")
	outsideTarget := filepath.Join(baseParent, "outside_secret.txt")
	if err := os.WriteFile(outsideTarget, []byte("keep-me"), 0o644); err != nil {
		t.Fatalf("failed to seed outside target: %v", err)
	}

	// 1. Reject traversal/absolute CustomPath in NewClient
	evilCustomPaths := []string{
		"../../../../../../root/.ssh/authorized_keys",
		"../../../../../../etc/ld.so.preload",
		"/etc/cron.d",
		`..\outside`,
		"sub/../../outside",
		".",
	}
	for _, cp := range evilCustomPaths {
		if _, err := NewClient(&Config{SavePath: saveDir, CustomPath: cp}); err == nil {
			t.Fatalf("expected NewClient to reject unsafe CustomPath %q", cp)
		}
	}

	// 2. Reject empty SavePath
	if _, err := NewClient(&Config{SavePath: ""}); err == nil {
		t.Fatal("expected NewClient to reject empty SavePath")
	}

	// 3. Reject traversal/absolute fileKey in SendFile, SendContent, and Delete
	client, err := NewClient(&Config{SavePath: saveDir, CustomPath: "1/2"})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	evilFileKeys := []string{
		"../outside_secret.txt",
		"../../outside_secret.txt",
		"../../../../../../etc/ld.so.preload",
		"/etc/passwd",
		`..\..\outside_secret.txt`,
		"a/../../outside_secret.txt",
		".",
	}
	for _, fk := range evilFileKeys {
		if _, err := client.SendContent(fk, []byte("pwned"), time.Now()); err == nil {
			t.Fatalf("expected SendContent to reject unsafe fileKey %q", fk)
		}
		if _, err := client.SendFile(fk, strings.NewReader("pwned"), "text/plain", time.Now()); err == nil {
			t.Fatalf("expected SendFile to reject unsafe fileKey %q", fk)
		}
		if err := client.Delete(fk); err == nil {
			t.Fatalf("expected Delete to reject unsafe fileKey %q", fk)
		}
	}

	// Outside file must remain untouched
	gotOutside, err := os.ReadFile(outsideTarget)
	if err != nil || string(gotOutside) != "keep-me" {
		t.Fatalf("outside target modified or deleted: err=%v content=%q", err, string(gotOutside))
	}

	// 4. Symlink escape inside SavePath must also be rejected
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	symlinkDir := filepath.Join(saveDir, "escape_link")
	if err := os.Symlink(baseParent, symlinkDir); err == nil {
		if _, err := NewClient(&Config{SavePath: saveDir, CustomPath: "escape_link"}); err == nil {
			t.Fatal("expected NewClient to reject symlink CustomPath escaping SavePath")
		}
	}
}

func TestLocalFS_LegitimateNestedAndDelete(t *testing.T) {
	saveDir := t.TempDir()
	client, err := NewClient(&Config{SavePath: saveDir, CustomPath: "1/2/backups"})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	savedPath, err := client.SendContent("folder/foo..bar.md", []byte("ok"), time.Now())
	if err != nil {
		t.Fatalf("SendContent failed for legitimate path: %v", err)
	}
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("expected saved file at %s: %v", savedPath, err)
	}

	if err := client.Delete("folder/foo..bar.md"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := os.Stat(savedPath); !os.IsNotExist(err) {
		t.Fatalf("expected file to be deleted, got err=%v", err)
	}
}

package devcontainer

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func TestRunInitializeCommand_Parallel(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	conf := &config.DevContainerConfig{}
	command := []string{
		executable,
		"-test.run=^TestInitializeCommandBarrierHelper$",
		listener.Addr().String(),
	}
	conf.InitializeCommand = types.LifecycleHook{"first": command, "second": command}
	workspace := t.TempDir()
	done := make(chan struct{})
	var runErr error
	go func() {
		runErr = runInitializeCommand(
			ctx,
			workspace,
			conf,
			[]string{"DEVSY_INITIALIZE_BARRIER_HELPER=1"},
		)
		close(done)
	}()
	t.Cleanup(func() { cancel(); <-done })
	// Both commands must start before either can finish, even on a slow runner.
	connections := make([]net.Conn, 0, 2)
	for range 2 {
		connection, err := listener.Accept()
		if err != nil {
			t.Fatalf("initialize commands did not reach barrier: %v", err)
		}
		defer func() { _ = connection.Close() }()
		connections = append(connections, connection)
	}
	for _, connection := range connections {
		if _, err := connection.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	<-done
	if runErr != nil {
		t.Fatalf("unexpected error: %v", runErr)
	}
}

func TestInitializeCommandBarrierHelper(t *testing.T) {
	if os.Getenv("DEVSY_INITIALIZE_BARRIER_HELPER") != "1" {
		return
	}
	//nolint:gosec // G704: the parent test supplies its own loopback barrier listener address.
	connection, err := net.DialTimeout("tcp", os.Args[len(os.Args)-1], 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	if err := connection.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(connection, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
}

func TestRunInitializeCommand_ParallelErrorCollection(t *testing.T) {
	tmpDir := t.TempDir()
	markerFile := filepath.Join(tmpDir, "success.out")

	conf := &config.DevContainerConfig{}
	conf.InitializeCommand = types.LifecycleHook{
		"will-fail":    {"sh", "-c", "exit 1"},
		"will-succeed": {"sh", "-c", "printf ok > " + markerFile},
	}

	err := runInitializeCommand(context.Background(), tmpDir, conf, nil)
	if err == nil {
		t.Fatal("expected error from failing command")
	}
	if !contains(err.Error(), "will-fail") {
		t.Fatalf("error should mention 'will-fail', got: %v", err)
	}

	data, readErr := os.ReadFile(markerFile) //nolint:gosec // G304 - test temp file
	if readErr != nil {
		t.Fatalf("success marker not written; parallel commands should all run: %v", readErr)
	}
	if string(data) != "ok" {
		t.Fatalf("expected marker content 'ok', got %q", string(data))
	}
}

func TestRunInitializeCommand_SingleKey(t *testing.T) {
	tmpDir := t.TempDir()
	outFile := filepath.Join(tmpDir, "single.out")

	conf := &config.DevContainerConfig{}
	conf.InitializeCommand = types.LifecycleHook{
		"write-file": {"sh", "-c", "printf single > " + outFile},
	}

	err := runInitializeCommand(context.Background(), tmpDir, conf, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(outFile) //nolint:gosec // G304 - test temp file
	if err != nil {
		t.Fatalf("output file not created: %v", err)
	}
	if string(data) != "single" {
		t.Fatalf("expected 'single', got %q", string(data))
	}
}

func TestRunInitializeCommand_StringFormat(t *testing.T) {
	tmpDir := t.TempDir()
	outFile := filepath.Join(tmpDir, "string.out")

	conf := &config.DevContainerConfig{}
	// String format produces a single anonymous key with one-element slice.
	conf.InitializeCommand = types.LifecycleHook{
		"": {"printf stringfmt > " + outFile},
	}

	err := runInitializeCommand(context.Background(), tmpDir, conf, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(outFile) //nolint:gosec // G304 - test temp file
	if err != nil {
		t.Fatalf("output file not created: %v", err)
	}
	if string(data) != "stringfmt" {
		t.Fatalf("expected 'stringfmt', got %q", string(data))
	}
}

func TestRunInitializeCommand_Empty(t *testing.T) {
	// nil config
	conf := &config.DevContainerConfig{}
	if err := runInitializeCommand(context.Background(), t.TempDir(), conf, nil); err != nil {
		t.Fatalf("nil InitializeCommand should return nil, got: %v", err)
	}

	// empty map
	conf.InitializeCommand = types.LifecycleHook{}
	if err := runInitializeCommand(context.Background(), t.TempDir(), conf, nil); err != nil {
		t.Fatalf("empty InitializeCommand should return nil, got: %v", err)
	}
}

func TestRunInitializeCommand_EmptyEntry(t *testing.T) {
	conf := &config.DevContainerConfig{}
	conf.InitializeCommand = types.LifecycleHook{
		"noop": {},
	}

	// An empty command slice must produce a normal error, not a panic.
	err := runInitializeCommand(context.Background(), t.TempDir(), conf, nil)
	if err == nil {
		t.Fatal("expected error for empty command entry")
	}
	if !contains(err.Error(), "noop") {
		t.Fatalf("error should name the empty command, got: %v", err)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestGetWorkspace_CustomWorkspaceMount(t *testing.T) {
	customMount := "type=bind,source=/host/src=one,target=/custom-ws=a=b"
	conf := &config.DevContainerConfig{
		WorkspaceMount: new(customMount),
	}

	mount, folder := getWorkspace("/ignored", "ws-id", conf)

	if !contains(mount, customMount) {
		t.Fatalf("expected workspaceMount string to contain original, got %q", mount)
	}
	if folder != "/custom-ws=a=b" {
		t.Fatalf("expected target /custom-ws=a=b, got %q", folder)
	}
}

func TestGetWorkspace_DefaultMount(t *testing.T) {
	conf := &config.DevContainerConfig{}

	mount, folder := getWorkspace("/home/user/project", "abc123", conf)

	if !contains(mount, "type=bind") || !contains(mount, "source=/home/user/project") {
		t.Fatalf("expected bind mount with source, got %q", mount)
	}
	if !contains(mount, "target=/workspaces/abc123") {
		t.Fatalf("expected target /workspaces/abc123, got %q", mount)
	}
	if folder != "/workspaces/abc123" {
		t.Fatalf("expected /workspaces/abc123, got %q", folder)
	}
}

func TestGetWorkspace_DefaultMountWithWorkspaceFolder(t *testing.T) {
	conf := &config.DevContainerConfig{
		WorkspaceFolder: "/app",
	}

	mount, folder := getWorkspace("/home/user/project", "ws-id", conf)

	if !contains(mount, "type=bind") || !contains(mount, "target=/app") {
		t.Fatalf("expected bind mount with target /app, got %q", mount)
	}
	if folder != "/app" {
		t.Fatalf("expected /app, got %q", folder)
	}
}

func TestGetWorkspace_EmptyWorkspaceMount(t *testing.T) {
	conf := &config.DevContainerConfig{
		WorkspaceMount: new(""),
	}

	mount, folder := getWorkspace("/home/user/project", "ws-id", conf)

	if mount != "" {
		t.Fatalf("expected empty mount string (suppressed), got %q", mount)
	}
	if folder != "/workspaces/ws-id" {
		t.Fatalf("expected default folder, got %q", folder)
	}
}

func TestGetWorkspace_NilWorkspaceMount(t *testing.T) {
	conf := &config.DevContainerConfig{}

	mount, folder := getWorkspace("/home/user/project", "ws-id", conf)

	if !contains(mount, "type=bind") {
		t.Fatalf("expected default bind mount for nil WorkspaceMount, got %q", mount)
	}
	if folder != "/workspaces/ws-id" {
		t.Fatalf("expected default folder, got %q", folder)
	}
}

func TestGetWorkspace_UserConsistencyPreserved(t *testing.T) {
	customMount := "type=bind,source=/src,target=/ws,consistency=delegated"
	conf := &config.DevContainerConfig{
		WorkspaceMount: new(customMount),
	}

	mount, _ := getWorkspace("/ignored", "ws-id", conf)

	if !contains(mount, "consistency=delegated") {
		t.Fatalf("expected user consistency=delegated preserved, got %q", mount)
	}
	if contains(mount, "consistency='consistent'") {
		t.Fatalf(
			"default consistency should not be appended when user specifies one, got %q",
			mount,
		)
	}
}

func TestMountHasConsistency(t *testing.T) {
	tests := []struct {
		mount string
		want  bool
	}{
		{"type=bind,source=/s,target=/t,consistency=cached", true},
		{"type=bind,source=/s,target=/t,consistency='consistent'", true},
		{"type=bind,source=/s,target=/t", false},
	}
	for _, tt := range tests {
		if got := mountHasConsistency(tt.mount); got != tt.want {
			t.Errorf("mountHasConsistency(%q) = %v, want %v", tt.mount, got, tt.want)
		}
	}
}

func TestMountSetConsistency(t *testing.T) {
	const testConsistency = "delegated"
	wantSuffix := "consistency='" + testConsistency + "'"
	tests := []struct {
		name  string
		mount string
		value string
		want  string
	}{
		{
			name:  "appends when no consistency present",
			mount: "type=bind,source=/s,target=/t",
			value: testConsistency,
			want:  "type=bind,source=/s,target=/t," + wantSuffix,
		},
		{
			name:  "replaces existing single-quoted default",
			mount: "type=bind,source=/s,target=/t,consistency='consistent'",
			value: testConsistency,
			want:  "type=bind,source=/s,target=/t," + wantSuffix,
		},
		{
			name:  "replaces existing unquoted value",
			mount: "type=bind,source=/s,target=/t,consistency=cached",
			value: testConsistency,
			want:  "type=bind,source=/s,target=/t," + wantSuffix,
		},
		{
			name:  "preserves suppressed (empty) mount",
			mount: "",
			value: testConsistency,
			want:  "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mountSetConsistency(tt.mount, tt.value)
			if got != tt.want {
				t.Errorf(
					"mountSetConsistency(%q, %q) =\n  %q\nwant:\n  %q",
					tt.mount,
					tt.value,
					got,
					tt.want,
				)
			}
		})
	}
}

func TestUpOptionsToBuildOptions(t *testing.T) {
	up := UpOptions{
		Pull:                  true,
		ForceBuild:            true,
		ForceDockerless:       true,
		ExtraDevContainerPath: "/extra.json",
		NoBuild:               true,
		RegistryCache:         "registry.example.com/cache",
	}

	got := up.toBuildOptions()

	// Build flags carried via the embedded CLIOptions must survive the
	// conversion (regression guard against the old lossy field-by-field copy).
	if !got.Pull {
		t.Error("Pull should be carried through to BuildOptions")
	}
	if !got.ForceBuild {
		t.Error("ForceBuild should be carried through to BuildOptions")
	}
	if !got.ForceDockerless {
		t.Error("ForceDockerless should be carried through to BuildOptions")
	}
	if got.ExtraDevContainerPath != "/extra.json" {
		t.Errorf("ExtraDevContainerPath = %q, want /extra.json", got.ExtraDevContainerPath)
	}

	// Up-specific overrides.
	if !got.NoBuild {
		t.Error("NoBuild override should be applied")
	}
	if got.RegistryCache != "registry.example.com/cache" {
		t.Errorf("RegistryCache = %q, want registry.example.com/cache", got.RegistryCache)
	}
}

func TestGetWorkspace_ComposeDefaultsToRoot(t *testing.T) {
	conf := &config.DevContainerConfig{}
	conf.DockerComposeFile = []string{"compose.yml"}
	conf.Service = "app"

	mount, folder := getWorkspace("/home/user/project", "ws-id", conf)

	if mount != "" || folder != "/" {
		t.Fatalf("got mount %q and folder %q, want no mount and /", mount, folder)
	}

	conf.WorkspaceFolder = "/src"
	if _, folder = getWorkspace("/home/user/project", "ws-id", conf); folder != "/src" {
		t.Fatalf("got folder %q, want /src", folder)
	}
}

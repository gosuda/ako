package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runHelm(t *testing.T, args ...string) error {
	t.Helper()
	return helmCommand().Run(t.Context(), append([]string{"helm"}, args...))
}

func captureHelmStdout(t *testing.T, run func() error) (string, error) {
	t.Helper()

	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = writer

	runErr := run()

	if err := writer.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	os.Stdout = original

	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read captured output: %v", err)
	}

	return string(output), runErr
}

func runRealHelmForCLITest(t *testing.T, args ...string) {
	t.Helper()

	output, err := exec.Command("helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

func setupHelmCLILoopbackRepo(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("helm"); err != nil {
		t.Skipf("helm executable not found in PATH: %v", err)
	}

	root := t.TempDir()
	t.Setenv("HELM_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("HELM_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("HELM_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("HOME", root)

	chartDir := filepath.Join(root, "chart", "bread")
	if err := os.MkdirAll(filepath.Join(chartDir, "templates"), 0o755); err != nil {
		t.Fatalf("create chart dir: %v", err)
	}
	chartYAML := "apiVersion: v2\nname: bread\nversion: 0.1.0\nappVersion: 1.16.0\ndescription: A Helm chart for Kubernetes\n"
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte(chartYAML), 0o644); err != nil {
		t.Fatalf("write Chart.yaml: %v", err)
	}
	template := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-bread\n"
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "configmap.yaml"), []byte(template), 0o644); err != nil {
		t.Fatalf("write template: %v", err)
	}

	repoDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("create repo dir: %v", err)
	}
	runRealHelmForCLITest(t, "package", chartDir, "--destination", repoDir)

	server := httptest.NewServer(http.FileServer(http.Dir(repoDir)))
	t.Cleanup(server.Close)

	runRealHelmForCLITest(t, "repo", "index", repoDir, "--url", server.URL)

	return server.URL
}

func TestHelmCommandsRejectInvalidArgsBeforeInvokingHelm(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "repo add no args", args: []string{"repo", "add"}, want: "usage:"},
		{name: "repo add one arg", args: []string{"repo", "add", "bitnami"}, want: "usage:"},
		{name: "repo add extra arg", args: []string{"repo", "add", "bitnami", "https://example.invalid/charts", "extra"}, want: "usage:"},
		{name: "repo add name with space", args: []string{"repo", "add", "my repo", "https://example.invalid/charts"}, want: "usage:"},
		{name: "repo add invalid scheme", args: []string{"repo", "add", "bitnami", "ftp://example.invalid/charts"}, want: "usage:"},
		{name: "repo add url without host", args: []string{"repo", "add", "bitnami", "https://"}, want: "usage:"},
		{name: "repo add dry-run invalid scheme", args: []string{"repo", "add", "--dry-run", "bitnami", "ftp://example.invalid/charts"}, want: "usage:"},
		{name: "search no args", args: []string{"search"}, want: "usage:"},
		{name: "search one arg", args: []string{"search", "hub"}, want: "usage:"},
		{name: "search extra arg", args: []string{"search", "hub", "valkey", "extra"}, want: "usage:"},
		{name: "release list extra arg", args: []string{"release", "list", "extra"}, want: "usage:"},
		{name: "release install no args", args: []string{"release", "install"}, want: "usage:"},
		{name: "release install without repo url", args: []string{"release", "install", "mysite", "wordpress"}, want: "--repo-url"},
		{name: "release install dry-run without repo url", args: []string{"release", "install", "--dry-run", "mysite", "wordpress"}, want: "--repo-url"},
		{name: "release install invalid repo url", args: []string{"release", "install", "--repo-url", "notaurl", "mysite", "wordpress"}, want: "usage:"},
		{name: "release uninstall no args", args: []string{"release", "uninstall"}, want: "usage:"},
		{name: "release uninstall dry-run no args", args: []string{"release", "uninstall", "--dry-run"}, want: "usage:"},
		{name: "release uninstall extra arg", args: []string{"release", "uninstall", "mysite", "extra"}, want: "usage:"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runHelm(t, tc.args...)
			if err == nil {
				t.Fatal("got nil error, want invalid arguments to be rejected")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q: want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestHelmCommandsPropagateMissingHelmExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cases := []struct {
		name string
		args []string
	}{
		{name: "repo list", args: []string{"repo", "list"}},
		{name: "repo add", args: []string{"repo", "add", "bitnami", "https://example.invalid/charts"}},
		{name: "repo remove", args: []string{"repo", "remove", "bitnami"}},
		{name: "search", args: []string{"search", "hub", "valkey"}},
		{name: "release list", args: []string{"release", "list"}},
		{name: "release install", args: []string{"release", "install", "--repo-url", "https://example.invalid/charts", "mysite", "wordpress"}},
		{name: "release uninstall", args: []string{"release", "uninstall", "mysite"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runHelm(t, tc.args...)
			if err == nil {
				t.Fatal("got nil error, want missing helm executable to propagate")
			}
			message := strings.ToLower(err.Error())
			if !strings.Contains(message, "helm") || !strings.Contains(message, "not found") {
				t.Errorf("error %q: want it to name helm as not found", err)
			}
		})
	}
}

func TestHelmDryRunValidatesAndReportsPlanWithoutHelmExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "repo add",
			args: []string{"repo", "add", "--dry-run", "bitnami", "https://example.invalid/charts"},
			want: `dry-run: helm "repo" "add" "bitnami" "https://example.invalid/charts"`,
		},
		{
			name: "repo remove",
			args: []string{"repo", "remove", "--dry-run", "bitnami"},
			want: `dry-run: helm "repo" "remove" "bitnami"`,
		},
		{
			name: "release install",
			args: []string{"release", "install", "--dry-run", "--repo-url", "https://example.invalid/charts", "--namespace", "demo", "--kube-context", "kind-test", "mysite", "wordpress"},
			want: `dry-run: helm "install" "mysite" "wordpress" "--repo" "https://example.invalid/charts" "--namespace" "demo" "--kube-context" "kind-test"`,
		},
		{
			name: "release uninstall",
			args: []string{"release", "uninstall", "--dry-run", "--namespace", "demo", "mysite"},
			want: `dry-run: helm "uninstall" "mysite" "--namespace" "demo"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output, err := captureHelmStdout(t, func() error {
				return runHelm(t, tc.args...)
			})
			if err != nil {
				t.Fatalf("ako helm %s: %v", strings.Join(tc.args, " "), err)
			}
			if got := strings.TrimSpace(output); got != tc.want {
				t.Errorf("dry-run output: got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHelmCLIRealRepoAddListAndSearchWithLoopbackIndex(t *testing.T) {
	serverURL := setupHelmCLILoopbackRepo(t)

	if err := runHelm(t, "repo", "add", "demo", serverURL); err != nil {
		t.Fatalf("ako helm repo add demo %q: %v", serverURL, err)
	}

	listOutput, err := captureHelmStdout(t, func() error {
		return runHelm(t, "repo", "list")
	})
	if err != nil {
		t.Fatalf("ako helm repo list: %v", err)
	}
	for _, want := range []string{"demo", serverURL} {
		if !strings.Contains(listOutput, want) {
			t.Errorf("repo list output %q: want it to contain %q", listOutput, want)
		}
	}

	searchOutput, err := captureHelmStdout(t, func() error {
		return runHelm(t, "search", "demo", "bread")
	})
	if err != nil {
		t.Fatalf("ako helm search demo bread: %v", err)
	}
	for _, want := range []string{"demo/bread", "0.1.0", "1.16.0", "A Helm chart for Kubernetes", serverURL, "demo"} {
		if !strings.Contains(searchOutput, want) {
			t.Errorf("search output %q: want it to contain %q", searchOutput, want)
		}
	}

	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer denied.Close()

	err = runHelm(t, "repo", "add", "blocked", denied.URL)
	if err == nil {
		t.Fatal("ako helm repo add against 403 index: got nil error, want denied repository to propagate")
	}
	if !strings.Contains(err.Error(), "helm repo add") {
		t.Errorf("error %q: want it to name the helm repo add operation", err)
	}
}

package k8s

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func captureHelmCommandStdout(t *testing.T, run func() error) (string, error) {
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

func runRealHelmForTest(t *testing.T, args ...string) {
	t.Helper()

	output, err := exec.Command("helm", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

func setupLoopbackHelmRepo(t *testing.T) string {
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
	runRealHelmForTest(t, "package", chartDir, "--destination", repoDir)

	server := httptest.NewServer(http.FileServer(http.Dir(repoDir)))
	t.Cleanup(server.Close)

	runRealHelmForTest(t, "repo", "index", repoDir, "--url", server.URL)

	if err := AddHelmRepoContext(t.Context(), "demo", server.URL); err != nil {
		t.Fatalf("AddHelmRepoContext(demo, %q): %v", server.URL, err)
	}

	return server.URL
}

func TestDecodeHelmSearchResultRealWireFormatAndMalformed(t *testing.T) {
	valid, err := decodeHelmSearchResult([]byte(`[{"name":"demo/bread","version":"0.1.0","app_version":"1.16.0","description":"A Helm chart for Kubernetes"}]`))
	if err != nil {
		t.Fatalf("decode real-shaped search JSON: %v", err)
	}
	if len(valid) != 1 {
		t.Fatalf("decoded charts: got %d, want 1", len(valid))
	}
	item := valid[0]
	if item.Name != "demo/bread" || item.Version != "0.1.0" || item.AppVersion != "1.16.0" || item.Description != "A Helm chart for Kubernetes" {
		t.Errorf("decoded chart: got %+v, want identity demo/bread version 0.1.0 app_version 1.16.0 with description", item)
	}

	malformed := []string{
		"",
		"not json",
		`[{"name":}]`,
		`{"name":"demo/bread"}`,
		`[{"version":"0.1.0"}]`,
		`[{"name":"demo/bread"}] trailing`,
	}
	for _, input := range malformed {
		if _, err := decodeHelmSearchResult([]byte(input)); err == nil {
			t.Errorf("decode %q: got nil error, want malformed search JSON rejected", input)
		}
	}
}

func TestRealHelmRepoListSearchAndPrintWithLoopbackIndex(t *testing.T) {
	serverURL := setupLoopbackHelmRepo(t)
	ctx := t.Context()

	repos, err := ListHelmReposContext(ctx)
	if err != nil {
		t.Fatalf("ListHelmReposContext: %v", err)
	}
	foundRepo := false
	for _, repo := range repos {
		if repo.Name == "demo" && repo.URL == serverURL {
			foundRepo = true
		}
	}
	if !foundRepo {
		t.Fatalf("repo list: got %+v, want demo at %q", repos, serverURL)
	}

	result, err := SearchHelmChartContext(ctx, "demo", "bread")
	if err != nil {
		t.Fatalf("SearchHelmChartContext(demo, bread): %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("search result: got %d charts, want 1: %+v", len(result), result)
	}
	chart := result[0]
	if chart.Name != "demo/bread" {
		t.Errorf("chart name: got %q, want %q", chart.Name, "demo/bread")
	}
	if chart.Version != "0.1.0" || chart.AppVersion != "1.16.0" || chart.Description != "A Helm chart for Kubernetes" {
		t.Errorf("chart fields: got version %q app_version %q description %q", chart.Version, chart.AppVersion, chart.Description)
	}
	if chart.Repository.Name != "demo" || chart.Repository.URL != serverURL {
		t.Errorf("chart repository: got name %q url %q, want demo at %q", chart.Repository.Name, chart.Repository.URL, serverURL)
	}
	if chart.URL != "" {
		t.Errorf("search invented a chart download URL: %q", chart.URL)
	}

	output, err := captureHelmCommandStdout(t, func() error {
		result.Print()
		return nil
	})
	if err != nil {
		t.Fatalf("print search result: %v", err)
	}
	for _, want := range []string{"demo/bread", "0.1.0", "1.16.0", "A Helm chart for Kubernetes", serverURL, "demo"} {
		if !strings.Contains(output, want) {
			t.Errorf("printed output %q: want it to contain %q", output, want)
		}
	}

	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer denied.Close()

	err = AddHelmRepoContext(ctx, "blocked", denied.URL)
	if err == nil {
		t.Fatal("AddHelmRepoContext against 403 index: got nil error, want denied repository to propagate")
	}
	if !strings.Contains(err.Error(), "helm repo add") {
		t.Errorf("error %q: want it to name the helm repo add operation", err)
	}
}

func TestHelmContextOperationsPropagateMissingHelmExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()

	chart := HelmSearchItem{Name: "demo/bread", Version: "0.1.0"}
	chart.Repository.Name = "demo"
	chart.Repository.URL = "https://example.invalid/charts"

	calls := []struct {
		name string
		call func() error
	}{
		{
			name: "search",
			call: func() error {
				_, err := SearchHelmChartContext(ctx, "hub", "valkey")
				return err
			},
		},
		{
			name: "repo list",
			call: func() error {
				_, err := ListHelmReposContext(ctx)
				return err
			},
		},
		{
			name: "repo add",
			call: func() error {
				return AddHelmRepoContext(ctx, "bitnami", "https://example.invalid/charts")
			},
		},
		{
			name: "repo remove",
			call: func() error {
				return RemoveHelmRepoContext(ctx, "bitnami")
			},
		},
		{
			name: "release list",
			call: func() error {
				_, err := ListHelmReleasesContext(ctx, HelmReleaseOptions{Namespace: "default", KubeContext: ""})
				return err
			},
		},
		{
			name: "install",
			call: func() error {
				return InstallHelmChartContext(ctx, chart, "mysite", HelmReleaseOptions{Namespace: "default"})
			},
		},
		{
			name: "uninstall",
			call: func() error {
				return UninstallHelmChartContext(ctx, "mysite", HelmReleaseOptions{Namespace: "default"})
			},
		},
	}

	for _, tc := range calls {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if err == nil {
				t.Fatal("got nil error, want missing helm executable to propagate")
			}
			if !errors.Is(err, exec.ErrNotFound) {
				t.Errorf("error: got %v, want it to wrap exec.ErrNotFound", err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "helm") {
				t.Errorf("error %q: want it to name helm", err)
			}
		})
	}
}

func TestHelmDryRunOperationsReportQuotedArgvWithoutHelmExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()

	chart := HelmSearchItem{Name: "demo/bread", Version: "0.1.0", AppVersion: "1.16.0"}
	chart.Repository.Name = "demo"
	chart.Repository.URL = "http://127.0.0.1:1234"

	cases := []struct {
		name string
		call func() error
		want string
	}{
		{
			name: "install keeps shell metacharacters in one argv token",
			call: func() error {
				return InstallHelmChartContext(ctx, chart, "rel;echo pwned", HelmReleaseOptions{Namespace: "demo", DryRun: true})
			},
			want: `dry-run: helm "install" "rel;echo pwned" "bread" "--repo" "http://127.0.0.1:1234" "--namespace" "demo"`,
		},
		{
			name: "uninstall",
			call: func() error {
				return UninstallHelmChartContext(ctx, "mysite", HelmReleaseOptions{Namespace: "demo", KubeContext: "kind-test", DryRun: true})
			},
			want: `dry-run: helm "uninstall" "mysite" "--namespace" "demo" "--kube-context" "kind-test"`,
		},
		{
			name: "repo add",
			call: func() error {
				return AddHelmRepoWithOptionsContext(ctx, "demo", "http://127.0.0.1:1234", HelmRepoOptions{DryRun: true})
			},
			want: `dry-run: helm "repo" "add" "demo" "http://127.0.0.1:1234"`,
		},
		{
			name: "repo remove",
			call: func() error {
				return RemoveHelmRepoWithOptionsContext(ctx, "demo", HelmRepoOptions{DryRun: true})
			},
			want: `dry-run: helm "repo" "remove" "demo"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			output, err := captureHelmCommandStdout(t, tc.call)
			if err != nil {
				t.Fatalf("dry-run call: %v", err)
			}
			if got := strings.TrimSpace(output); got != tc.want {
				t.Errorf("dry-run output: got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInstallHelmChartDryRunUsesQualifiedNameWithoutRepoURL(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	chart := HelmSearchItem{Name: "demo/bread", Version: "0.1.0"}
	chart.Repository.Name = "demo"

	output, err := captureHelmCommandStdout(t, func() error {
		return InstallHelmChartContext(t.Context(), chart, "mysite", HelmReleaseOptions{Namespace: "demo", DryRun: true})
	})
	if err != nil {
		t.Fatalf("InstallHelmChartContext dry-run: %v", err)
	}

	want := `dry-run: helm "install" "mysite" "demo/bread" "--namespace" "demo"`
	if got := strings.TrimSpace(output); got != want {
		t.Errorf("dry-run output: got %q, want %q", got, want)
	}
}

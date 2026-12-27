package k8s

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func setupHelmChartTestEnv(t *testing.T) string {
	t.Helper()

	if _, err := exec.LookPath("helm"); err != nil {
		t.Skipf("helm executable not found in PATH: %v", err)
	}

	root := t.TempDir()
	t.Setenv("HELM_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("HELM_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("HELM_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("HOME", root)

	return root
}

func writeHelmChartSentinel(t *testing.T, chartDir string, chartYAML string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Join(chartDir, "templates"), 0o755); err != nil {
		t.Fatalf("create sentinel chart dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte(chartYAML), 0o644); err != nil {
		t.Fatalf("write sentinel Chart.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "keep.txt"), []byte("user content\n"), 0o644); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}
}

func assertHelmChartSentinelUnchanged(t *testing.T, chartDir string, chartYAML string) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(chartDir, "templates", "keep.txt"))
	if err != nil {
		t.Fatalf("read sentinel file: %v", err)
	}
	if string(data) != "user content\n" {
		t.Errorf("sentinel file: got %q, want preserved %q", data, "user content\n")
	}

	chartData, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read sentinel Chart.yaml: %v", err)
	}
	if string(chartData) != chartYAML {
		t.Errorf("sentinel Chart.yaml: got %q, want preserved %q", chartData, chartYAML)
	}
}

func helmChartArchiveEntryNames(t *testing.T, archivePath string) []string {
	t.Helper()

	file, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer file.Close()

	gzipped, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("read archive gzip header: %v", err)
	}
	defer gzipped.Close()

	reader := tar.NewReader(gzipped)
	names := []string{}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read archive entry: %v", err)
		}
		names = append(names, header.Name)
	}

	return names
}

func TestRealHelmChartLifecycleCreateLintTemplatePackage(t *testing.T) {
	root := setupHelmChartTestEnv(t)
	ctx := t.Context()

	chartParent := filepath.Join(root, "charts")
	if err := os.MkdirAll(chartParent, 0o755); err != nil {
		t.Fatalf("create chart parent dir: %v", err)
	}
	chartDir := filepath.Join(chartParent, "bread")

	if err := CreateHelmChartContext(ctx, chartDir, HelmChartCreateOptions{}); err != nil {
		t.Fatalf("CreateHelmChartContext(%s): %v", chartDir, err)
	}

	chartYAML, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read created Chart.yaml: %v", err)
	}
	var metadata helmChartMetadata
	if err := yaml.Unmarshal(chartYAML, &metadata); err != nil {
		t.Fatalf("parse created Chart.yaml: %v", err)
	}
	if metadata.Name != "bread" || metadata.Version == "" {
		t.Fatalf("created chart identity: got %+v, want name bread with a version", metadata)
	}

	if err := LintHelmChartContext(ctx, chartDir); err != nil {
		t.Fatalf("LintHelmChartContext(%s): %v", chartDir, err)
	}

	rendered, err := TemplateHelmChartContext(ctx, "mysite", chartDir)
	if err != nil {
		t.Fatalf("TemplateHelmChartContext(mysite, %s): %v", chartDir, err)
	}
	for _, want := range []string{"kind: Deployment", "mysite-bread"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered chart %q: want it to contain %q", rendered, want)
		}
	}

	destination := filepath.Join(root, "dist")
	archivePath, err := PackageHelmChartContext(ctx, chartDir, HelmChartPackageOptions{Destination: destination})
	if err != nil {
		t.Fatalf("PackageHelmChartContext(%s): %v", chartDir, err)
	}

	wantArchivePath := filepath.Join(destination, metadata.Name+"-"+metadata.Version+".tgz")
	if archivePath != wantArchivePath {
		t.Errorf("packaged archive path: got %q, want %q derived from Chart.yaml identity", archivePath, wantArchivePath)
	}
	archiveBytes, err := os.ReadFile(wantArchivePath)
	if err != nil {
		t.Fatalf("read packaged archive: %v", err)
	}
	if len(archiveBytes) == 0 {
		t.Fatal("packaged archive: got empty file, want a usable chart archive")
	}

	entryNames := helmChartArchiveEntryNames(t, wantArchivePath)
	for _, want := range []string{"bread/Chart.yaml", "bread/templates/deployment.yaml"} {
		found := false
		for _, name := range entryNames {
			if name == want {
				found = true
			}
		}
		if !found {
			t.Errorf("archive entries %v: want %q present", entryNames, want)
		}
	}

	if _, err := PackageHelmChartContext(ctx, chartDir, HelmChartPackageOptions{Destination: destination}); err == nil {
		t.Fatal("second PackageHelmChartContext to the same destination: got nil error, want existing archive refusal")
	}
	afterBytes, err := os.ReadFile(wantArchivePath)
	if err != nil {
		t.Fatalf("re-read packaged archive: %v", err)
	}
	if !bytes.Equal(afterBytes, archiveBytes) {
		t.Errorf("existing archive after refused package: got %d bytes differing from the original %d bytes, want the user archive preserved", len(afterBytes), len(archiveBytes))
	}

	sentinelPath := filepath.Join(chartDir, "templates", "keep.txt")
	if err := os.WriteFile(sentinelPath, []byte("user content\n"), 0o644); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}
	if err := CreateHelmChartContext(ctx, chartDir, HelmChartCreateOptions{}); err == nil {
		t.Fatal("CreateHelmChartContext on an existing chart directory: got nil error, want refusal")
	}
	chartYAMMAfter, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml after refused create: %v", err)
	}
	if !bytes.Equal(chartYAMMAfter, chartYAML) {
		t.Errorf("Chart.yaml after refused create: got %q, want preserved %q", chartYAMMAfter, chartYAML)
	}
	sentinel, err := os.ReadFile(sentinelPath)
	if err != nil {
		t.Fatalf("read sentinel file after refused create: %v", err)
	}
	if string(sentinel) != "user content\n" {
		t.Errorf("sentinel file after refused create: got %q, want preserved %q", sentinel, "user content\n")
	}

	emptyCrumbDir := filepath.Join(root, "empty", "crumb")
	if err := os.MkdirAll(emptyCrumbDir, 0o755); err != nil {
		t.Fatalf("create empty crumb dir: %v", err)
	}
	if err := CreateHelmChartContext(ctx, emptyCrumbDir, HelmChartCreateOptions{}); err != nil {
		t.Fatalf("CreateHelmChartContext(%s): %v", emptyCrumbDir, err)
	}
	crumbChartYAML, err := os.ReadFile(filepath.Join(emptyCrumbDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read crumb Chart.yaml: %v", err)
	}
	var crumbMetadata helmChartMetadata
	if err := yaml.Unmarshal(crumbChartYAML, &crumbMetadata); err != nil {
		t.Fatalf("parse crumb Chart.yaml: %v", err)
	}
	if crumbMetadata.Name != "crumb" || crumbMetadata.Version == "" {
		t.Fatalf("created crumb chart identity: got %+v, want name crumb with a version", crumbMetadata)
	}
	if err := LintHelmChartContext(ctx, emptyCrumbDir); err != nil {
		t.Fatalf("LintHelmChartContext(%s): %v", emptyCrumbDir, err)
	}
}

func TestHelmChartOperationsPropagateMissingHelmExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()

	root := t.TempDir()
	chartDir := filepath.Join(root, "bread")
	chartYAML := "apiVersion: v2\nname: bread\nversion: 0.2.0\n"
	writeHelmChartSentinel(t, chartDir, chartYAML)

	newChart := filepath.Join(root, "newchart")
	destination := filepath.Join(root, "dist")

	calls := []struct {
		name string
		call func() error
	}{
		{
			name: "create",
			call: func() error {
				return CreateHelmChartContext(ctx, newChart, HelmChartCreateOptions{})
			},
		},
		{
			name: "lint",
			call: func() error {
				return LintHelmChartContext(ctx, chartDir)
			},
		},
		{
			name: "template",
			call: func() error {
				_, err := TemplateHelmChartContext(ctx, "mysite", chartDir)
				return err
			},
		},
		{
			name: "package",
			call: func() error {
				_, err := PackageHelmChartContext(ctx, chartDir, HelmChartPackageOptions{Destination: destination})
				return err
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

	if _, err := os.Lstat(newChart); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("create target after missing helm: got stat error %v, want no path written", err)
	}
	if _, err := os.Lstat(filepath.Join(destination, "bread-0.2.0.tgz")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("package archive after missing helm: got stat error %v, want no archive written", err)
	}
	assertHelmChartSentinelUnchanged(t, chartDir, chartYAML)
}

func TestHelmChartDryRunRefusesExistingTargetsWithoutWriting(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx := t.Context()

	root := t.TempDir()
	chartDir := filepath.Join(root, "bread")
	chartYAML := "apiVersion: v2\nname: bread\nversion: 0.2.0\n"
	writeHelmChartSentinel(t, chartDir, chartYAML)

	newChart := filepath.Join(root, "newchart")
	if err := CreateHelmChartContext(ctx, newChart, HelmChartCreateOptions{DryRun: true}); err != nil {
		t.Fatalf("dry-run create on a new path: %v", err)
	}
	if _, err := os.Lstat(newChart); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dry-run create target: got stat error %v, want no path written", err)
	}

	if err := CreateHelmChartContext(ctx, chartDir, HelmChartCreateOptions{DryRun: true}); err == nil {
		t.Error("dry-run create on an existing chart: got nil error, want refusal")
	}
	assertHelmChartSentinelUnchanged(t, chartDir, chartYAML)

	if err := CreateHelmChartContext(ctx, "-evil", HelmChartCreateOptions{DryRun: true}); err == nil {
		t.Error("dry-run create with an option-like directory: got nil error, want refusal")
	}

	destination := filepath.Join(root, "dist")
	if _, err := PackageHelmChartContext(ctx, chartDir, HelmChartPackageOptions{Destination: destination, DryRun: true}); err != nil {
		t.Fatalf("dry-run package to a new destination: %v", err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dry-run package destination: got stat error %v, want no directory written", err)
	}
	assertHelmChartSentinelUnchanged(t, chartDir, chartYAML)

	if _, err := PackageHelmChartContext(ctx, chartDir, HelmChartPackageOptions{Destination: "-evil", DryRun: true}); err == nil {
		t.Error("dry-run package with an option-like destination: got nil error, want refusal")
	}

	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatalf("create package destination: %v", err)
	}
	archivePath := filepath.Join(destination, "bread-0.2.0.tgz")
	if err := os.WriteFile(archivePath, []byte("user archive\n"), 0o644); err != nil {
		t.Fatalf("write existing archive: %v", err)
	}
	if _, err := PackageHelmChartContext(ctx, chartDir, HelmChartPackageOptions{Destination: destination, DryRun: true}); err == nil {
		t.Error("dry-run package with an existing archive: got nil error, want refusal")
	}
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read existing archive: %v", err)
	}
	if string(archiveBytes) != "user archive\n" {
		t.Errorf("existing archive after dry-run package: got %q, want preserved %q", archiveBytes, "user archive\n")
	}
}

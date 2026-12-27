package main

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

func setupHelmChartCLIScratch(t *testing.T) string {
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

type helmChartIdentity struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

func readHelmChartIdentity(t *testing.T, chartDir string) helmChartIdentity {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml: %v", err)
	}

	var identity helmChartIdentity
	if err := yaml.Unmarshal(data, &identity); err != nil {
		t.Fatalf("parse Chart.yaml: %v", err)
	}
	if identity.Name == "" || identity.Version == "" {
		t.Fatalf("Chart.yaml identity: got %+v, want name and version set", identity)
	}

	return identity
}

func writeSentinelChart(t *testing.T, chartDir string, chartYAML string) {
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

func assertSentinelChartUnchanged(t *testing.T, chartDir string, chartYAML string) {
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

func helmArchiveEntryNames(t *testing.T, archivePath string) []string {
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

func TestHelmChartLifecycleCreateLintTemplateAndPackageWithRealHelm(t *testing.T) {
	root := setupHelmChartCLIScratch(t)

	chartParent := filepath.Join(root, "charts")
	if err := os.MkdirAll(chartParent, 0o755); err != nil {
		t.Fatalf("create chart parent dir: %v", err)
	}
	chartDir := filepath.Join(chartParent, "bread")

	if err := runHelm(t, "chart", "create", chartDir); err != nil {
		t.Fatalf("ako helm chart create %s: %v", chartDir, err)
	}

	identity := readHelmChartIdentity(t, chartDir)
	if identity.Name != "bread" {
		t.Errorf("created chart name: got %q, want %q derived from the target directory", identity.Name, "bread")
	}

	deployment, err := os.ReadFile(filepath.Join(chartDir, "templates", "deployment.yaml"))
	if err != nil {
		t.Fatalf("read generated deployment template: %v", err)
	}
	if !strings.Contains(string(deployment), "kind: Deployment") {
		t.Errorf("generated deployment template %q: want it to contain a Deployment", deployment)
	}

	if err := runHelm(t, "chart", "lint", chartDir); err != nil {
		t.Fatalf("ako helm chart lint %s: %v", chartDir, err)
	}

	templateOutput, err := captureHelmStdout(t, func() error {
		return runHelm(t, "chart", "template", "mysite", chartDir)
	})
	if err != nil {
		t.Fatalf("ako helm chart template mysite %s: %v", chartDir, err)
	}
	for _, want := range []string{"kind: Deployment", "mysite-bread"} {
		if !strings.Contains(templateOutput, want) {
			t.Errorf("template output %q: want it to contain %q", templateOutput, want)
		}
	}

	destination := filepath.Join(root, "dist")
	if err := runHelm(t, "chart", "package", chartDir, "--destination", destination); err != nil {
		t.Fatalf("ako helm chart package %s --destination %s: %v", chartDir, destination, err)
	}

	archivePath := filepath.Join(destination, identity.Name+"-"+identity.Version+".tgz")
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read packaged archive %s: %v", archivePath, err)
	}
	if len(archiveBytes) == 0 {
		t.Fatalf("packaged archive %s: got empty file, want a usable chart archive", archivePath)
	}

	entryNames := helmArchiveEntryNames(t, archivePath)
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

	rendered, err := exec.Command("helm", "template", "mysite", archivePath).Output()
	if err != nil {
		t.Fatalf("helm template against packaged archive %s: %v", archivePath, err)
	}
	for _, want := range []string{"kind: Deployment", "mysite-bread"} {
		if !strings.Contains(string(rendered), want) {
			t.Errorf("rendered packaged archive output %q: want it to contain %q", rendered, want)
		}
	}

	if err := runHelm(t, "chart", "package", chartDir, "--destination", destination); err == nil {
		t.Fatal("second ako helm chart package to the same destination: got nil error, want existing archive refusal")
	}
	afterBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("re-read packaged archive: %v", err)
	}
	if !bytes.Equal(afterBytes, archiveBytes) {
		t.Errorf("existing archive after refused package: got %d bytes differing from the original %d bytes, want the user archive preserved", len(afterBytes), len(archiveBytes))
	}

	chartYAMLBefore, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml before refused create: %v", err)
	}
	sentinelPath := filepath.Join(chartDir, "templates", "keep.txt")
	if err := os.WriteFile(sentinelPath, []byte("user content\n"), 0o644); err != nil {
		t.Fatalf("write sentinel file: %v", err)
	}

	if err := runHelm(t, "chart", "create", chartDir); err == nil {
		t.Fatal("ako helm chart create on an existing chart directory: got nil error, want refusal")
	}

	chartYAMMAfter, err := os.ReadFile(filepath.Join(chartDir, "Chart.yaml"))
	if err != nil {
		t.Fatalf("read Chart.yaml after refused create: %v", err)
	}
	if !bytes.Equal(chartYAMMAfter, chartYAMLBefore) {
		t.Errorf("Chart.yaml after refused create: got %q, want preserved %q", chartYAMMAfter, chartYAMLBefore)
	}
	sentinel, err := os.ReadFile(sentinelPath)
	if err != nil {
		t.Fatalf("read sentinel file after refused create: %v", err)
	}
	if string(sentinel) != "user content\n" {
		t.Errorf("sentinel file after refused create: got %q, want preserved %q", sentinel, "user content\n")
	}
}

func TestHelmChartInvalidInvocationsPreserveExistingChart(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	root := t.TempDir()
	t.Chdir(root)
	chartDir := filepath.Join(root, "bread")
	chartYAML := "apiVersion: v2\nname: bread\nversion: 0.2.0\n"
	writeSentinelChart(t, chartDir, chartYAML)

	cases := [][]string{
		{"chart", "create"},
		{"chart", "create", chartDir, "extra"},
		{"chart", "create", "--", "-evil"},
		{"chart", "lint"},
		{"chart", "lint", chartDir, "extra"},
		{"chart", "template", "mysite"},
		{"chart", "template", "mysite", chartDir, "extra"},
		{"chart", "template", "--", "-evil", chartDir},
		{"chart", "package"},
		{"chart", "package", chartDir, "extra"},
		{"chart", "package", chartDir, "--destination", ""},
		{"chart", "package", "--destination", "-evil", chartDir},
		{"chart", "bogus", chartDir},
	}

	for _, args := range cases {
		err := runHelm(t, args...)
		if err == nil {
			t.Errorf("ako helm %s: got nil error, want invalid invocation rejected", strings.Join(args, " "))
		}
		if errors.Is(err, exec.ErrNotFound) {
			t.Errorf("ako helm %s: got error %v wrapping exec.ErrNotFound, want invalid invocation rejected before invoking helm", strings.Join(args, " "), err)
		}
		assertSentinelChartUnchanged(t, chartDir, chartYAML)
	}

	if _, err := os.Lstat("-evil"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("option-like operand -evil: got stat error %v, want no path created", err)
	}

	filePath := filepath.Join(root, "afile")
	if err := os.WriteFile(filePath, []byte("user file\n"), 0o644); err != nil {
		t.Fatalf("write existing file: %v", err)
	}
	if err := runHelm(t, "chart", "create", filePath); err == nil {
		t.Error("ako helm chart create on an existing file: got nil error, want refusal")
	}
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read existing file: %v", err)
	}
	if string(fileBytes) != "user file\n" {
		t.Errorf("existing file after refused create: got %q, want preserved %q", fileBytes, "user file\n")
	}
}

func TestHelmChartDryRunDoesNotWriteOrReplaceExistingTargets(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	root := t.TempDir()
	chartDir := filepath.Join(root, "bread")
	chartYAML := "apiVersion: v2\nname: bread\nversion: 0.2.0\n"
	writeSentinelChart(t, chartDir, chartYAML)

	newChart := filepath.Join(root, "newchart")
	if err := runHelm(t, "chart", "create", "--dry-run", newChart); err != nil {
		t.Fatalf("ako helm chart create --dry-run %s: %v", newChart, err)
	}
	if _, err := os.Lstat(newChart); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dry-run create target: got stat error %v, want no path written", err)
	}

	if err := runHelm(t, "chart", "create", "--dry-run", chartDir); err == nil {
		t.Error("ako helm chart create --dry-run on an existing chart: got nil error, want refusal")
	}
	assertSentinelChartUnchanged(t, chartDir, chartYAML)

	destination := filepath.Join(root, "dist")
	if err := runHelm(t, "chart", "package", chartDir, "--destination", destination, "--dry-run"); err != nil {
		t.Fatalf("ako helm chart package --dry-run %s --destination %s: %v", chartDir, destination, err)
	}
	if _, err := os.Lstat(destination); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("dry-run package destination: got stat error %v, want no directory written", err)
	}
	assertSentinelChartUnchanged(t, chartDir, chartYAML)

	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatalf("create package destination: %v", err)
	}
	archivePath := filepath.Join(destination, "bread-0.2.0.tgz")
	if err := os.WriteFile(archivePath, []byte("user archive\n"), 0o644); err != nil {
		t.Fatalf("write existing archive: %v", err)
	}
	if err := runHelm(t, "chart", "package", "--dry-run", chartDir, "--destination", destination); err == nil {
		t.Error("ako helm chart package --dry-run with an existing archive: got nil error, want refusal")
	}
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatalf("read existing archive: %v", err)
	}
	if string(archiveBytes) != "user archive\n" {
		t.Errorf("existing archive after dry-run package: got %q, want preserved %q", archiveBytes, "user archive\n")
	}
}

func TestHelmChartCommandsPropagateMissingHelmExecutable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	root := t.TempDir()
	chartDir := filepath.Join(root, "bread")
	chartYAML := "apiVersion: v2\nname: bread\nversion: 0.2.0\n"
	writeSentinelChart(t, chartDir, chartYAML)

	newChart := filepath.Join(root, "newchart")
	destination := filepath.Join(root, "dist")

	cases := []struct {
		name string
		args []string
	}{
		{name: "create", args: []string{"chart", "create", newChart}},
		{name: "lint", args: []string{"chart", "lint", chartDir}},
		{name: "template", args: []string{"chart", "template", "mysite", chartDir}},
		{name: "package", args: []string{"chart", "package", chartDir, "--destination", destination}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runHelm(t, tc.args...)
			if err == nil {
				t.Fatalf("ako helm %s: got nil error, want missing helm executable to propagate", strings.Join(tc.args, " "))
			}
			message := strings.ToLower(err.Error())
			if !strings.Contains(message, "helm") || !strings.Contains(message, "not found") {
				t.Errorf("error %q: want it to name helm as not found", err)
			}
		})
	}

	if _, err := os.Lstat(newChart); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("create target after missing helm: got stat error %v, want no path written", err)
	}
	if _, err := os.Lstat(filepath.Join(destination, "bread-0.2.0.tgz")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("package archive after missing helm: got stat error %v, want no archive written", err)
	}
	assertSentinelChartUnchanged(t, chartDir, chartYAML)
}

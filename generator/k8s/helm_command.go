package k8s

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/AlecAivazis/survey/v2"

	"github.com/gosuda/ako/util/table"
)

type HelmSearchItem struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Version     string `json:"version"`
	AppVersion  string `json:"app_version"`
	Description string `json:"description"`
	Repository  struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	} `json:"repository"`
}

type HelmSearchResult []HelmSearchItem

func (result HelmSearchResult) Print() {
	tbl := table.NewTableBuilder("Name", "URL", "Version", "AppVersion", "Description", "Repository URL", "Repository Name")
	for _, item := range result {
		tbl.AppendRow(item.displayName(), item.URL, item.Version, item.AppVersion, item.Description, item.Repository.URL, item.Repository.Name)
	}
	tbl.Print()
}

func (item HelmSearchItem) displayName() string {
	if item.Name != "" {
		return item.Name
	}
	if item.URL != "" {
		return filepath.Base(item.URL)
	}
	return ""
}

func (item HelmSearchItem) shortName() string {
	if item.Name != "" {
		if idx := strings.LastIndex(item.Name, "/"); idx >= 0 {
			return item.Name[idx+1:]
		}
		return item.Name
	}
	if item.URL != "" {
		return filepath.Base(item.URL)
	}
	return ""
}

func printHelmDryRun(args []string) {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = strconv.Quote(arg)
	}
	fmt.Printf("dry-run: helm %s\n", strings.Join(quoted, " "))
}

func helmError(operation string, err error, stderr string) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("helm %s: helm executable not found in PATH: %w", operation, err)
	}
	if message := strings.TrimSpace(stderr); message != "" {
		return fmt.Errorf("helm %s: %w: %s", operation, err, message)
	}
	return fmt.Errorf("helm %s: %w", operation, err)
}

func runHelmOutput(ctx context.Context, operation string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "helm", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, helmError(operation, err, stderr.String())
	}
	return output, nil
}

func runHelm(ctx context.Context, operation string, args ...string) error {
	cmd := exec.CommandContext(ctx, "helm", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return helmError(operation, err, "")
	}
	return nil
}

func kubeContextArgs(kubeContext string) []string {
	args := []string{}
	if kubeContext != "" {
		args = append(args, "--kube-context", kubeContext)
	}
	return args
}

func helmSearchPattern(repo string, query string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	query = strings.Trim(strings.TrimSpace(query), "/")
	if repo != "" && (query == repo || strings.HasPrefix(query, repo+"/")) {
		return query
	}
	parts := []string{}
	for _, part := range []string{repo, query} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "/")
}

func SearchHelmChartContext(ctx context.Context, repo string, query string) (HelmSearchResult, error) {
	output, err := runHelmOutput(ctx, "search repo", "search", "repo", helmSearchPattern(repo, query), "-o", "json")
	if err != nil {
		return nil, err
	}

	result, err := decodeHelmSearchResult(output)
	if err != nil {
		return nil, err
	}
	if err := enrichHelmSearchResult(ctx, result, repo); err != nil {
		return nil, err
	}

	return result, nil
}

func decodeHelmSearchResult(output []byte) (HelmSearchResult, error) {
	result := HelmSearchResult{}
	if err := json.Unmarshal(output, &result); err != nil {
		return nil, fmt.Errorf("helm search repo: decode JSON: %w", err)
	}
	for i, item := range result {
		if item.Name == "" && item.URL == "" {
			return nil, fmt.Errorf("helm search repo: chart result %d has no name or URL", i)
		}
	}
	return result, nil
}

func helmRepoName(name, repo string) string {
	if idx := strings.Index(name, "/"); idx >= 0 {
		return name[:idx]
	}
	trimmed := strings.TrimSpace(repo)
	if idx := strings.Index(trimmed, "/"); idx >= 0 {
		return trimmed[:idx]
	}
	return trimmed
}

func enrichHelmSearchResult(ctx context.Context, result HelmSearchResult, repo string) error {
	missing := make(map[string]struct{})
	for i := range result {
		if result[i].Repository.Name == "" {
			result[i].Repository.Name = helmRepoName(result[i].Name, repo)
		}
		if result[i].Name == "" && result[i].Repository.Name != "" && result[i].URL != "" {
			result[i].Name = result[i].Repository.Name + "/" + filepath.Base(result[i].URL)
		}
		if result[i].Repository.URL == "" && result[i].Repository.Name != "" {
			missing[result[i].Repository.Name] = struct{}{}
		}
	}
	if len(missing) > 0 {
		repos, err := ListHelmReposContext(ctx)
		if err != nil {
			return err
		}
		repoURLs := make(map[string]string, len(repos))
		for _, r := range repos {
			repoURLs[r.Name] = r.URL
		}
		for i := range result {
			if result[i].Repository.URL == "" {
				if url, ok := repoURLs[result[i].Repository.Name]; ok {
					result[i].Repository.URL = url
				}
			}
		}
	}
	return nil
}

func SelectHelmChartFromRepo(repo string, query string) (HelmSearchItem, error) {
	charts, err := SearchHelmChartContext(context.Background(), repo, query)
	if err != nil {
		return HelmSearchItem{}, err
	}

	if len(charts) == 0 {
		return HelmSearchItem{}, fmt.Errorf("no helm chart found for %s", repo)
	}

	candidates := make([]string, len(charts))
	for i, chart := range charts {
		candidates[i] = fmt.Sprintf("%s: %s => %s", chart.displayName(), chart.Version, chart.Description)
	}

	var selectedName string
	if err := survey.AskOne(&survey.Select{
		Message: "Select a chart",
		Options: candidates,
	}, &selectedName); err != nil {
		return HelmSearchItem{}, err
	}

	selectedIndex := slices.Index(candidates, selectedName)

	if selectedIndex == -1 {
		return HelmSearchItem{}, fmt.Errorf("invalid selection: %s", selectedName)
	}

	selectedChart := charts[selectedIndex]
	return selectedChart, nil
}

func helmInstallArgs(chart HelmSearchItem, releaseName string, options HelmReleaseOptions) []string {
	args := []string{"install", releaseName}
	if chart.Repository.URL != "" {
		args = append(args, chart.shortName(), "--repo", chart.Repository.URL)
	} else if strings.Contains(chart.Name, "/") {
		args = append(args, chart.Name)
	} else if chart.Repository.Name != "" {
		args = append(args, chart.Repository.Name+"/"+chart.shortName())
	} else {
		args = append(args, chart.shortName())
	}
	args = append(args, "--namespace", options.Namespace)
	args = append(args, kubeContextArgs(options.KubeContext)...)
	return args
}

func InstallHelmChartContext(ctx context.Context, chart HelmSearchItem, releaseName string, options HelmReleaseOptions) error {
	args := helmInstallArgs(chart, releaseName, options)
	if options.DryRun {
		printHelmDryRun(args)
		return nil
	}
	return runHelm(ctx, "install", args...)
}

func InstallHelmChart(chart HelmSearchItem, releaseName string, namespace string) error {
	return InstallHelmChartContext(context.Background(), chart, releaseName, HelmReleaseOptions{Namespace: namespace})
}

type HelmReleaseListItem struct {
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	Revision   string `json:"revision"`
	Updated    string `json:"updated"`
	Status     string `json:"status"`
	Chart      string `json:"chart"`
	AppVersion string `json:"app_version"`
}

type HelmReleaseListResult []HelmReleaseListItem

type HelmReleaseOptions struct {
	Namespace   string
	KubeContext string
	DryRun      bool
}

func ListHelmReleasesContext(ctx context.Context, options HelmReleaseOptions) (HelmReleaseListResult, error) {
	args := []string{"list", "--namespace", options.Namespace}
	args = append(args, kubeContextArgs(options.KubeContext)...)
	args = append(args, "-o", "json")

	output, err := runHelmOutput(ctx, "list", args...)
	if err != nil {
		return nil, err
	}

	result := HelmReleaseListResult{}
	if err := json.Unmarshal(output, &result); err != nil {
		return nil, fmt.Errorf("helm list: decode JSON: %w", err)
	}

	return result, nil
}

func ListHelmReleases(namespace string) (HelmReleaseListResult, error) {
	return ListHelmReleasesContext(context.Background(), HelmReleaseOptions{Namespace: namespace})
}

func SelectHelmRelease(releases HelmReleaseListResult) (HelmReleaseListItem, error) {
	if len(releases) == 0 {
		return HelmReleaseListItem{}, fmt.Errorf("no helm release found")
	}

	candidates := make([]string, len(releases))
	for i, release := range releases {
		candidates[i] = fmt.Sprintf("%s: %s => %s", release.Name, release.Chart, release.Status)
	}

	var selectedName string
	if err := survey.AskOne(&survey.Select{
		Message: "Select a release",
		Options: candidates,
	}, &selectedName); err != nil {
		return HelmReleaseListItem{}, err
	}

	selectedIndex := slices.Index(candidates, selectedName)

	if selectedIndex == -1 {
		return HelmReleaseListItem{}, fmt.Errorf("invalid selection: %s", selectedName)
	}

	selectedRelease := releases[selectedIndex]
	return selectedRelease, nil
}

func UninstallHelmChartContext(ctx context.Context, releaseName string, options HelmReleaseOptions) error {
	args := []string{"uninstall", releaseName, "--namespace", options.Namespace}
	args = append(args, kubeContextArgs(options.KubeContext)...)
	if options.DryRun {
		printHelmDryRun(args)
		return nil
	}
	return runHelm(ctx, "uninstall", args...)
}

func UninstallHelmChart(releaseName string, namespace string) error {
	return UninstallHelmChartContext(context.Background(), releaseName, HelmReleaseOptions{Namespace: namespace})
}

type HelmRepoListItem struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type HelmRepoListResult []HelmRepoListItem

func (result HelmRepoListResult) Print() {
	tbl := table.NewTableBuilder("Name", "URL")
	for _, item := range result {
		tbl.AppendRow(item.Name, item.URL)
	}
	tbl.Print()
}

func ListHelmReposContext(ctx context.Context) (HelmRepoListResult, error) {
	output, err := runHelmOutput(ctx, "repo list", "repo", "list", "-o", "json")
	if err != nil {
		return nil, err
	}

	result := HelmRepoListResult{}
	if err := json.Unmarshal(output, &result); err != nil {
		return nil, fmt.Errorf("helm repo list: decode JSON: %w", err)
	}

	return result, nil
}

func ListHelmRepos() (HelmRepoListResult, error) {
	return ListHelmReposContext(context.Background())
}

type HelmRepoOptions struct {
	DryRun bool
}

func AddHelmRepoContext(ctx context.Context, name string, url string) error {
	return AddHelmRepoWithOptionsContext(ctx, name, url, HelmRepoOptions{})
}

func AddHelmRepoWithOptionsContext(ctx context.Context, name string, url string, options HelmRepoOptions) error {
	args := []string{"repo", "add", name, url}
	if options.DryRun {
		printHelmDryRun(args)
		return nil
	}
	_, err := runHelmOutput(ctx, "repo add", args...)
	return err
}

func AddHelmRepo(name string, url string) error {
	return AddHelmRepoContext(context.Background(), name, url)
}

func SelectHelmRepo(repos HelmRepoListResult) (HelmRepoListItem, error) {
	if len(repos) == 0 {
		return HelmRepoListItem{}, fmt.Errorf("no helm repo found")
	}

	candidates := make([]string, len(repos))
	for i, repo := range repos {
		candidates[i] = fmt.Sprintf("%s: %s", repo.Name, repo.URL)
	}

	var selectedName string
	if err := survey.AskOne(&survey.Select{
		Message: "Select a repo",
		Options: candidates,
	}, &selectedName); err != nil {
		return HelmRepoListItem{}, err
	}

	selectedIndex := slices.Index(candidates, selectedName)

	if selectedIndex == -1 {
		return HelmRepoListItem{}, fmt.Errorf("invalid selection: %s", selectedName)
	}

	selectedRepo := repos[selectedIndex]
	return selectedRepo, nil
}

func RemoveHelmRepoContext(ctx context.Context, name string) error {
	return RemoveHelmRepoWithOptionsContext(ctx, name, HelmRepoOptions{})
}

func RemoveHelmRepoWithOptionsContext(ctx context.Context, name string, options HelmRepoOptions) error {
	args := []string{"repo", "remove", name}
	if options.DryRun {
		printHelmDryRun(args)
		return nil
	}
	_, err := runHelmOutput(ctx, "repo remove", args...)
	return err
}

func RemoveHelmRepo(name string) error {
	return RemoveHelmRepoContext(context.Background(), name)
}

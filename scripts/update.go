package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/crane"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/panascais-docker/toolkit"
	"github.com/spf13/cobra"
)

const (
	minimumLine    = "1.24"
	releasesURL    = "https://go.dev/dl/?mode=json&include=all"
	moduleProxyURL = "https://proxy.golang.org/"
	dockerImage    = "docker.io/library/docker:29-cli"
)

var (
	architectures  = []string{"amd64", "arm64"}
	releasePattern = regexp.MustCompile(`^go((\d+\.\d+)\.\d+)$`)
	bases          = []base{
		{variant: "alpine", repository: "docker.io/library/alpine", tag: regexp.MustCompile(`^3\.\d+$`)},
		{variant: "trixie", repository: "docker.io/library/debian", tag: regexp.MustCompile(`^trixie-slim$`)},
	}
	tools = []tool{
		{name: "gobuildcache", repository: "richardartoul/gobuildcache", release: regexp.MustCompile(`^v(1\.\d+\.\d+)$`)},
		{name: "golangci-lint", repository: "golangci/golangci-lint", release: regexp.MustCompile(`^v(2\.\d+\.\d+)$`), asset: "golangci-lint-%s-linux-%s.tar.gz"},
		{name: "govulncheck", module: "golang.org/x/vuln", release: regexp.MustCompile(`^v(1\.\d+\.\d+)$`)},
	}
)

type base struct {
	variant    string
	repository string
	tag        *regexp.Regexp
}

type tool struct {
	name       string
	repository string
	module     string
	release    *regexp.Regexp
	asset      string
}

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type goRelease struct {
	Version string   `json:"version"`
	Stable  bool     `json:"stable"`
	Files   []goFile `json:"files"`
}

type goFile struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Kind   string `json:"kind"`
	SHA256 string `json:"sha256"`
}

func updateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: `Pin the newest base images, Go patch per line and tools, printing the changed lines as a JSON array`,
		Args:  cobra.NoArgs,
		RunE:  func(command *cobra.Command, _ []string) error { return update(command.Context()) },
	}
}

func update(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	basesBefore, err := toolkit.ReadConfiguration[toolkit.Configuration](basesFile)
	if err != nil {
		return err
	}

	linesBefore, err := toolkit.ReadConfiguration[toolkit.Configuration](linesFile)
	if err != nil {
		return err
	}

	toolPinsBefore, err := toolkit.ReadConfiguration[toolkit.Configuration](toolsFile)
	if err != nil {
		return err
	}

	content, err := fetch(ctx, releasesURL, nil)
	if err != nil {
		return err
	}

	var releases []goRelease
	if err := json.Unmarshal(content, &releases); err != nil {
		return fmt.Errorf("parsing %s: %w", releasesURL, err)
	}

	lines, err := resolveLines(releases)
	if err != nil {
		return err
	}

	basePins, err := resolveBases(ctx, basesBefore)
	if err != nil {
		return err
	}

	toolPins, err := resolveTools(ctx, toolPinsBefore)
	if err != nil {
		return err
	}

	if lines.equal(linesBefore) && basePins.equal(basesBefore) && toolPins.equal(toolPinsBefore) {
		fmt.Println("[]")

		return nil
	}

	for path, value := range map[string]configuration{basesFile: basePins, linesFile: lines, toolsFile: toolPins} {
		if err := toolkit.WriteConfiguration(path, value); err != nil {
			return err
		}
	}

	changed := changedLines(lines, linesBefore)
	if !basePins.equal(basesBefore) || !toolPins.equal(toolPinsBefore) {
		changed = toolkit.SortedKeys(lines)
	}

	encoded, err := json.Marshal(changed)
	if err != nil {
		return err
	}

	fmt.Println(string(encoded))

	return nil
}

func changedLines(lines, linesBefore configuration) []string {
	changed := []string{}
	for _, line := range toolkit.SortedKeys(lines) {
		if lines.changed(linesBefore, line) {
			changed = append(changed, line)
		}
	}

	return changed
}

func resolveLines(releases []goRelease) (configuration, error) {
	newest := map[string]goRelease{}
	for _, release := range releases {
		match := releasePattern.FindStringSubmatch(release.Version)
		if match == nil || !release.Stable || toolkit.CompareKeys(match[2], minimumLine) < 0 {
			continue
		}

		release.Version = match[1]
		if current, found := newest[match[2]]; !found || toolkit.CompareKeys(current.Version, release.Version) < 0 {
			newest[match[2]] = release
		}
	}

	if len(newest) == 0 {
		return nil, fmt.Errorf("no stable go release from %s on in %s", minimumLine, releasesURL)
	}

	lines := configuration{}
	for line, release := range newest {
		lines.set(line, "version", release.Version)
		for _, architecture := range architectures {
			index := slices.IndexFunc(release.Files, func(file goFile) bool {
				return file.OS == "linux" && file.Kind == "archive" && file.Arch == architecture
			})
			if index < 0 || !toolkit.DigestPattern.MatchString("sha256:"+release.Files[index].SHA256) {
				return nil, fmt.Errorf("go %s has no linux %s archive with a sha256 digest", release.Version, architecture)
			}

			lines.set(line, architecture, "sha256:"+release.Files[index].SHA256)
		}
	}

	return lines, nil
}

func resolveBases(ctx context.Context, basesBefore configuration) (configuration, error) {
	pins := configuration{}
	for _, base := range bases {
		names, err := upstreamTags(ctx, base.repository)
		if err != nil {
			return nil, err
		}

		matching := slices.DeleteFunc(names, func(tag string) bool { return !base.tag.MatchString(tag) })
		if len(matching) == 0 {
			return nil, fmt.Errorf("no %s tag in %s matches %s", base.variant, base.repository, base.tag)
		}

		image := base.repository + ":" + slices.MaxFunc(matching, toolkit.CompareKeys)
		before := basesBefore[base.variant]

		pinned := ""
		if before["image"] == image {
			pinned = before["digest"]
		}

		digest, err := fetchDigest(ctx, image, pinned)
		if err != nil {
			return nil, err
		}

		if digest == "" {
			image, digest = before["image"], before["digest"]
		}

		if digest == "" {
			return nil, fmt.Errorf("%s has no image for every architecture", image)
		}

		pins.set(base.variant, "image", image)
		pins.set(base.variant, "digest", digest)
	}

	return pins, nil
}

func fetchDigest(ctx context.Context, image, pinned string) (string, error) {
	head, err := crane.Head(image, registryOptions(ctx)...)
	if toolkit.Missing(err) {
		return "", nil
	}

	if err != nil || head.Digest.String() == pinned {
		return pinned, err
	}

	repository, _, _ := strings.Cut(image, ":")

	manifest, err := crane.Manifest(repository+"@"+head.Digest.String(), registryOptions(ctx)...)
	if err != nil {
		return "", err
	}

	index, err := v1.ParseIndexManifest(bytes.NewReader(manifest))
	if err != nil {
		return "", err
	}

	for _, architecture := range architectures {
		if !slices.ContainsFunc(index.Manifests, func(entry v1.Descriptor) bool {
			return entry.Platform != nil && entry.Platform.Architecture == architecture
		}) {
			return "", nil
		}
	}

	return head.Digest.String(), nil
}

func upstreamTags(ctx context.Context, repository string) ([]string, error) {
	return crane.ListTags(strings.TrimPrefix(repository, "docker.io/"), append(registryOptions(ctx), func(options *crane.Options) {
		options.Name = append(options.Name, name.WithDefaultRegistry("registry-1.docker.io"))
	})...)
}

func registryOptions(ctx context.Context) []crane.Option {
	return []crane.Option{crane.WithContext(ctx), func(options *crane.Options) {
		options.Remote = append(options.Remote, remote.WithPageSize(1_000_000))
	}}
}

func resolveTools(ctx context.Context, toolPinsBefore configuration) (configuration, error) {
	pins := configuration{}
	for _, tool := range tools {
		releases, err := tool.releases(ctx)
		if err != nil {
			return nil, err
		}

		pin, err := tool.pin(releases)
		if err != nil {
			return nil, err
		}

		pins[tool.name] = pin
	}

	pinned := ""
	if toolPinsBefore["docker"]["image"] == dockerImage {
		pinned = toolPinsBefore["docker"]["digest"]
	}

	digest, err := fetchDigest(ctx, dockerImage, pinned)
	if err != nil {
		return nil, err
	}

	if digest = cmp.Or(digest, pinned); digest == "" {
		return nil, fmt.Errorf("%s has no image for every architecture", dockerImage)
	}

	pins.set("docker", "image", dockerImage)
	pins.set("docker", "digest", digest)

	return pins, nil
}

func (tool tool) releases(ctx context.Context) ([]githubRelease, error) {
	if tool.module != "" {
		content, err := fetch(ctx, moduleProxyURL+tool.module+"/@latest", nil)
		if err != nil {
			return nil, err
		}

		var latest struct {
			Version string `json:"Version"`
		}
		if err := json.Unmarshal(content, &latest); err != nil {
			return nil, fmt.Errorf("parsing %s latest version: %w", tool.module, err)
		}

		return []githubRelease{{TagName: latest.Version}}, nil
	}

	content, err := fetch(ctx, "https://api.github.com/repos/"+tool.repository+"/releases", githubHeaders())
	if err != nil {
		return nil, err
	}

	var releases []githubRelease
	if err := json.Unmarshal(content, &releases); err != nil {
		return nil, fmt.Errorf("parsing %s releases: %w", tool.repository, err)
	}

	return releases, nil
}

func (tool tool) pin(releases []githubRelease) (map[string]string, error) {
	for _, release := range releases {
		match := tool.release.FindStringSubmatch(release.TagName)
		if match == nil || release.Draft || release.Prerelease {
			continue
		}

		pin := map[string]string{"version": match[1]}
		if tool.asset == "" {
			return pin, nil
		}

		for _, architecture := range architectures {
			asset := fmt.Sprintf(tool.asset, match[1], architecture)
			index := slices.IndexFunc(release.Assets, func(candidate githubAsset) bool { return candidate.Name == asset })
			if index < 0 || !toolkit.DigestPattern.MatchString(release.Assets[index].Digest) {
				return nil, fmt.Errorf("%s %s has no %s with a sha256 digest", tool.name, match[1], asset)
			}

			pin[architecture] = release.Assets[index].Digest
		}

		return pin, nil
	}

	return nil, fmt.Errorf("no %s release found in %s", tool.name, cmp.Or(tool.repository, tool.module))
}

func githubHeaders() map[string]string {
	headers := map[string]string{"Accept": "application/vnd.github+json"}
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		headers["Authorization"] = "Bearer " + token
	}

	return headers
}

func fetch(ctx context.Context, url string, headers map[string]string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	for key, value := range headers {
		request.Header.Set(key, value)
	}

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching %s: %s", url, response.Status)
	}

	return io.ReadAll(response.Body)
}

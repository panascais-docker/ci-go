package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	digestsDirectory = "digests"
	defaultVariant   = "trixie"
)

type registry struct {
	host        string
	image       string
	secrets     string
	parallelism int
}

var registries = []registry{
	{host: "ghcr.io", image: "ghcr.io/panascais-docker/ci-go/ci-go", secrets: "CONTAINER", parallelism: 4},
	{image: "panascais/ci-go", secrets: "DOCKER", parallelism: 1},
	{host: "quay.io", image: "quay.io/panascais/ci-go", secrets: "QUAY", parallelism: 4},
}

type build struct {
	line          string
	variant       string
	base          string
	pin           map[string]string
	names         []string
	toolchainBase string
}

type bakeFile struct {
	Group  map[string]bakeGroup  `json:"group"`
	Target map[string]bakeTarget `json:"target"`
}

type bakeGroup struct {
	Targets []string `json:"targets"`
}

type bakeTarget struct {
	Args      map[string]string `json:"args"`
	Context   string            `json:"context"`
	Output    []string          `json:"output,omitzero"`
	Platforms []string          `json:"platforms"`
	Tags      []string          `json:"tags,omitzero"`
	Target    string            `json:"target"`
}

type export func(build build) (tags, outputs []string)

func buildCommand() *cobra.Command {
	var platform string

	command := &cobra.Command{
		Use:   "build <line>",
		Short: "Smoke test and build every variant of a line, pushing by digest on GitHub Actions and loading locally",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, arguments []string) error {
			return buildLine(command.Context(), arguments[0], platform)
		},
	}
	command.Flags().StringVar(&platform, "platform", "linux/"+runtime.GOARCH, "platform to smoke test and build")

	return command
}

func buildLine(ctx context.Context, line, platform string) error {
	lines, err := readConfiguration(linesFile)
	if err != nil {
		return err
	}

	basePins, err := readConfiguration(basesFile)
	if err != nil {
		return err
	}

	toolPins, err := readConfiguration(toolsFile)
	if err != nil {
		return err
	}

	builds, err := planBuilds(line, lines, basePins)
	if err != nil {
		return err
	}

	pushing := os.Getenv("GITHUB_ACTIONS") == "true"

	revision := "local"
	if pushing {
		if revision, err = output("git", "rev-parse", "--short", "HEAD"); err != nil {
			return err
		}

		for _, registry := range registries {
			if err := registry.login(); err != nil {
				return err
			}
		}

		_, architecture, _ := strings.Cut(platform, "/")
		for index, build := range builds {
			digest, _, err := fetchBase(ctx, build.variant, architecture)
			if err != nil {
				return err
			}

			builds[index].toolchainBase = baseImage + "@" + digest
		}
	}

	arguments := buildArguments(toolPins, lines, revision)

	smoke := func(build) ([]string, []string) { return nil, []string{"type=cacheonly"} }
	if err := bake(builds, arguments, platform, "smoke", smoke); err != nil {
		return err
	}

	if !pushing {
		load := func(build build) ([]string, []string) { return build.tags(registries...), nil }

		return bake(builds, arguments, platform, "image", load, "--load")
	}

	return push(builds, arguments, platform)
}

func planBuilds(line string, lines, basePins configuration) ([]build, error) {
	if _, found := lines[line]; !found {
		return nil, fmt.Errorf("invalid line %q, expected one of %s", line, strings.Join(sortedKeys(lines), ", "))
	}

	pin := lines[line]
	if !regexp.MustCompile(`^` + regexp.QuoteMeta(line) + `\.\d+$`).MatchString(pin["version"]) {
		return nil, fmt.Errorf("invalid go version %q for %s", pin["version"], line)
	}

	for _, architecture := range architectures {
		if !digestPattern.MatchString(pin[architecture]) {
			return nil, fmt.Errorf("invalid go %s digest %q for %s", architecture, pin[architecture], line)
		}
	}

	var builds []build
	for _, variant := range sortedKeys(basePins) {
		image, digest := basePins[variant]["image"], basePins[variant]["digest"]
		if image == "" || !digestPattern.MatchString(digest) {
			return nil, fmt.Errorf("invalid %s base %q@%q", variant, image, digest)
		}

		builds = append(builds, build{
			line:    line,
			variant: variant,
			base:    image + "@" + digest,
			pin:     pin,
			names:   resolveNames(sortedKeys(lines), line, variant, pin["version"]),
		})
	}

	return builds, nil
}

func resolveNames(lines []string, line, variant, version string) []string {
	names := aliases(lines, line, version, "-"+variant)
	if variant == defaultVariant {
		names = append(names, aliases(lines, line, version, "")...)
	}

	return names
}

func aliases(lines []string, line, version, suffix string) []string {
	major, _, _ := strings.Cut(line, ".")
	sameMajor := where(lines, func(candidate string) bool { return strings.HasPrefix(candidate, major+".") })

	names := []string{line + suffix, version + suffix}
	if slices.MaxFunc(sameMajor, compareKeys) == line {
		names = append(names, major+suffix)
	}

	if slices.MaxFunc(lines, compareKeys) == line {
		names = append(names, "latest"+suffix)
	}

	return names
}

func where(lines []string, keep func(string) bool) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return !keep(line) })
}

func buildArguments(toolPins, lines configuration, revision string) map[string]string {
	builder := lines[slices.MaxFunc(sortedKeys(lines), compareKeys)]
	arguments := map[string]string{
		"BUILD_DATE":              time.Now().UTC().Format(time.RFC3339),
		"BUILDER_GO_VERSION":      builder["version"],
		"BUILDER_GO_SHA256_AMD64": builder["amd64"],
		"BUILDER_GO_SHA256_ARM64": builder["arm64"],
		"VCS_REF":                 revision,
	}

	for name, pin := range toolPins {
		prefix := argumentPrefix(name)
		if pin["image"] != "" {
			arguments[prefix+"_IMAGE"] = pin["image"] + "@" + pin["digest"]

			continue
		}

		arguments[prefix+"_VERSION"] = pin["version"]
		for _, architecture := range architectures {
			if digest := pin[architecture]; digest != "" {
				arguments[prefix+"_SHA256_"+strings.ToUpper(architecture)] = digest
			}
		}
	}

	return arguments
}

func description(build build, arguments map[string]string) string {
	versions := []string{"go " + build.pin["version"]}
	for _, tool := range tools {
		versions = append(versions, tool.name+" "+arguments[argumentPrefix(tool.name)+"_VERSION"])
	}

	return "Panascais Go Continuous Integration Image (" + strings.Join(versions, ", ") + ")"
}

func argumentPrefix(name string) string {
	return strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

func (build build) target() string {
	return strings.ReplaceAll(build.line, ".", "_") + "-" + build.variant
}

func (build build) system() string {
	if build.variant == "alpine" {
		return "alpine"
	}

	return "debian"
}

func (build build) tags(registries ...registry) []string {
	var tags []string
	for _, registry := range registries {
		for _, name := range build.names {
			tags = append(tags, registry.image+":"+name)
		}
	}

	return tags
}

func push(builds []build, arguments map[string]string, platform string) error {
	var images []string
	for _, registry := range registries {
		images = append(images, registry.image)
	}

	metadataFile := filepath.Join(os.TempDir(), "ci-go-metadata.json")
	push := func(build) ([]string, []string) {
		return nil, []string{`type=image,"name=` + strings.Join(images, ",") + `",push-by-digest=true,name-canonical=true,push=true`}
	}
	if err := bake(builds, arguments, platform, "image", push, "--metadata-file", metadataFile); err != nil {
		return err
	}

	pushed, err := readPushedDigests(metadataFile, builds)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(digestsDirectory, 0o755); err != nil {
		return err
	}

	_, architecture, _ := strings.Cut(platform, "/")

	return writeConfiguration(filepath.Join(digestsDirectory, builds[0].line+"-"+architecture+".json"), pushed)
}

func readPushedDigests(metadataFile string, builds []build) (configuration, error) {
	content, err := os.ReadFile(metadataFile)
	if err != nil {
		return nil, err
	}

	var metadata map[string]json.RawMessage
	if err := json.Unmarshal(content, &metadata); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", metadataFile, err)
	}

	pushed := configuration{}
	for _, build := range builds {
		var result struct {
			Digest string `json:"containerimage.digest"`
		}
		if err := json.Unmarshal(metadata[build.target()], &result); err != nil || !digestPattern.MatchString(result.Digest) {
			return nil, fmt.Errorf("no pushed digest for %s in %s", build.target(), metadataFile)
		}

		pushed.set(build.line, build.variant, result.Digest)
	}

	return pushed, nil
}

func bake(builds []build, arguments map[string]string, platform, stage string, export export, flags ...string) error {
	definition, err := bakeDefinition(builds, arguments, platform, stage, export)
	if err != nil {
		return err
	}

	return retryRateLimited(func() *exec.Cmd {
		process := command("docker", slices.Concat([]string{"buildx", "bake", "--file", "-", "--progress=plain"}, flags)...)
		process.Stdin = bytes.NewReader(definition)

		return process
	})
}

func bakeDefinition(builds []build, arguments map[string]string, platform, stage string, export export) ([]byte, error) {
	targets := make(map[string]bakeTarget, len(builds))
	for _, build := range builds {
		args := maps.Clone(arguments)
		args["DESCRIPTION"] = description(build, arguments)
		args["BASE_IMAGE"] = build.base
		args["GO_VERSION"] = build.pin["version"]
		args["GO_SHA256_AMD64"] = build.pin["amd64"]
		args["GO_SHA256_ARM64"] = build.pin["arm64"]
		args["SYSTEM"] = build.system()
		if build.toolchainBase != "" {
			args["TOOLCHAIN_BASE"] = build.toolchainBase
		}

		tags, outputs := export(build)
		targets[build.target()] = bakeTarget{
			Args:      args,
			Context:   ".",
			Output:    outputs,
			Platforms: []string{platform},
			Tags:      tags,
			Target:    stage,
		}
	}

	return json.Marshal(bakeFile{
		Group:  map[string]bakeGroup{"default": {Targets: slices.Sorted(maps.Keys(targets))}},
		Target: targets,
	})
}

func (registry registry) login() error {
	arguments := []string{"login"}
	if registry.host != "" {
		arguments = append(arguments, registry.host)
	}

	login := command("docker", append(arguments, "-u", os.Getenv(registry.secrets+"_REGISTRY_USERNAME"), "--password-stdin")...)
	login.Stdout = os.Stderr
	login.Stdin = strings.NewReader(os.Getenv(registry.secrets + "_REGISTRY_TOKEN"))

	return login.Run()
}

func command(name string, arguments ...string) *exec.Cmd {
	process := exec.Command(name, arguments...)
	process.Stdout, process.Stderr = os.Stdout, os.Stderr

	return process
}

func retryRateLimited(create func() *exec.Cmd) error {
	for attempt := 0; ; attempt++ {
		var stderr bytes.Buffer
		process := create()
		process.Stderr = io.MultiWriter(process.Stderr, &stderr)

		err := process.Run()
		if err == nil || attempt == 5 || !strings.Contains(stderr.String(), "429 Too Many Requests") {
			return err
		}

		delay := time.Duration(30<<attempt)*time.Second + rand.N(30*time.Second)
		_, _ = fmt.Fprintf(os.Stderr, "rate limited by a registry, retrying in %s\n", delay.Round(time.Second))
		time.Sleep(delay)
	}
}

func output(name string, arguments ...string) (string, error) {
	process := exec.Command(name, arguments...)
	process.Stderr = os.Stderr

	result, err := process.Output()

	return strings.TrimSpace(string(result)), err
}

//go:build !pig_strip_bedrock_converse_stream

package bedrock

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// ambientAWSEnvironments are what the live-providers workflow exports to its test step: each variable present, empty when no secret is configured, and a bearer token, a
// profile and static keys of the real-looking kind when one is.
var ambientAWSEnvironments = []struct {
	name        string
	environment []string
}{
	{"no secret configured", []string{
		"AWS_PROFILE=", "AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY=", "AWS_SESSION_TOKEN=", "AWS_BEARER_TOKEN_BEDROCK=",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI=", "AWS_CONTAINER_CREDENTIALS_FULL_URI=", "AWS_WEB_IDENTITY_TOKEN_FILE=", "AWS_REGION=", "AWS_DEFAULT_REGION=",
	}},
	{"secrets configured", []string{
		"AWS_PROFILE=live", "AWS_ACCESS_KEY_ID=AKIAIOSFODNN7EXAMPLE", "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "AWS_SESSION_TOKEN=IQoJb3JpZ2luX2VjEXAMPLE",
		"AWS_BEARER_TOKEN_BEDROCK=ABSKQmVkcm9ja0FQSUtleS1leGFtcGxlLXRva2Vu", "AWS_REGION=eu-west-1", "AWS_DEFAULT_REGION=eu-west-1", "AWS_BEDROCK_SKIP_AUTH=0",
	}},
}

// withoutAWSEnvironment is environment with every AWS_ variable removed.
func withoutAWSEnvironment(environment []string) []string {
	kept := make([]string, 0, len(environment))
	for _, entry := range environment {
		if !strings.HasPrefix(entry, "AWS_") {
			kept = append(kept, entry)
		}
	}
	return kept
}

// A package run starts without the caller's AWS variables (TestMain), so a configured AWS_BEARER_TOKEN_BEDROCK, profile or static keys cannot change what a
// hermetic test does: under skip-auth over http:// PiG refuses to send a token (D196), and a wire test then waits for a request that never arrives.
func TestBedrockPackageRunsWithoutAmbientAWSEnvironment(t *testing.T) {
	if os.Getenv(keepAWSEnvironmentVariable) != "" {
		t.Skip("the caller's AWS environment is kept on purpose")
	}
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "AWS_") {
			t.Errorf("%s is set in the test process", strings.SplitN(entry, "=", 2)[0])
		}
	}
}

// The same test in a child test binary that is started with every AWS variable the workflow can export, real-looking values included.
func TestBedrockTestMainClearsConfiguredAWSEnvironment(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, ambient := range ambientAWSEnvironments {
		t.Run(ambient.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), executable, "-test.count=1", "-test.v", "-test.run", "^TestBedrockPackageRunsWithoutAmbientAWSEnvironment$")
			cmd.Env = append(withoutAWSEnvironment(os.Environ()), ambient.environment...)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "--- PASS: TestBedrockPackageRunsWithoutAmbientAWSEnvironment ") {
				t.Fatalf("child test binary: %v\n%s", err, output)
			}
		})
	}
}

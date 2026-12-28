package queue

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeploymentBundleUsesTrustedRecipe(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"app.py", "Dockerfile", "compose.yaml"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("candidate "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	first, err := deploymentBundle(root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := deploymentBundle(root)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("bundle must be deterministic")
	}
	files := map[string]string{}
	reader := tar.NewReader(bytes.NewReader(first))
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name] = string(content)
	}
	if files["Dockerfile"] != campaignDockerfile || files["compose.yaml"] != campaignCompose ||
		files["app/Dockerfile"] != "candidate Dockerfile" || files["app/app.py"] != "candidate app.py" ||
		!strings.Contains(files["Dockerfile"], "@sha256:") || !strings.Contains(files["compose.yaml"], "state:/data") {
		t.Fatal("deployment recipe or packaged source changed")
	}
}

// Optional integration test used by container CI and the qualification host.
func TestDeploymentBundleDockerSmoke(t *testing.T) {
	if os.Getenv("FORGE_DEPLOYMENT_TEST") != "1" {
		t.Skip("set FORGE_DEPLOYMENT_TEST=1 on a Docker host")
	}
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("../../scripts/fixtures/campaign-smoke-app.py")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{"app.py": fixture, "README.md": []byte("Fixture"), "LICENSE": []byte("Fixture")} {
		if err := os.WriteFile(filepath.Join(source, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := deploymentBundle(source)
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(root, "deploy.tar")
	if err = os.WriteFile(bundle, data, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "../../scripts/campaign-packager.py", "--check-bundle", bundle, "--state-dir", filepath.Join(root, "state"))
	if body, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("real deployment smoke failed: %v\n%s", err, body)
	} else {
		t.Log(string(body))
	}
}

package queue

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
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

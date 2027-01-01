package devloop

import (
	"os"
	"strings"
	"testing"
)

func TestSandboxPolicy(t *testing.T) {
	args := strings.Join(dockerArgs("test", nodeImage, "true", false), " ")
	for _, s := range []string{"--pull=never", "--read-only", "--network=none", "--user=10001", "--cap-drop=ALL", "--security-opt=no-new-privileges"} {
		if !strings.Contains(args, s) {
			t.Fatal(args)
		}
	}
	if strings.Contains(args, "--mount") || strings.Contains(args, "--privileged") {
		t.Fatal(args)
	}
	if _, e := dockerInput(map[string]string{"../host": "x"}); e == nil {
		t.Fatal("traversal")
	}
}
func TestDockerLive(t *testing.T) {
	if os.Getenv("AGENTUM_DOCKER_TEST") != "1" {
		t.Skip("opt in")
	}
	files := map[string]string{
		"package.json":           `{"scripts":{"test":"node --test","build":"node -e \"require('fs').writeFileSync('ready','ok')\""}}`,
		"tests/isolated.test.js": `const test=require('node:test'),a=require('node:assert/strict'),fs=require('fs');test('isolation',()=>{a.equal(process.getuid(),10001);a.equal(fs.readFileSync('ready','utf8'),'ok');a.equal(fs.existsSync('/var/run/docker.sock'),false);a.throws(()=>fs.writeFileSync('/etc/agentum-test','no'));a.deepEqual(Object.keys(require('os').networkInterfaces()),['lo']);})`,
	}
	r := RunDocker(t.Context(), files, false, nil)
	if !r.Passed || !strings.Contains(r.Steps[0].Output, "isolation") {
		t.Fatal(r)
	}
	files["tests/isolated.test.js"] = "throw Error('fixture-error')"
	r = RunDocker(t.Context(), files, false, nil)
	if r.Passed || r.Blocked || !strings.Contains(r.Steps[0].Output, "fixture-error") {
		t.Fatal(r)
	}
}

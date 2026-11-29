package plugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"
	"google.golang.org/protobuf/encoding/protojson"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"

	"github.com/Silo-Server/silo-server/internal/pluginhost"
)

type processRelayService struct {
	client   *pluginhost.Client
	manifest *pluginv1.PluginManifest
}

func (s processRelayService) RouteDescriptors(context.Context, int) ([]*pluginv1.HttpRouteDescriptor, error) {
	return s.manifest.GetHttpRoutes(), nil
}
func (processRelayService) ResolveAssetPath(context.Context, int, string) (string, error) {
	return "", nil
}
func (s processRelayService) HTTPRoutesClient(_ context.Context, _ int, capability string) (httpRouteClient, error) {
	return s.client.HTTPRoutes(capability)
}

// Cross the executable/manifest handshake and real gRPC boundary: a media body
// above the default gRPC receive limit works through the handoff and seeking.
// go-plugin raises the host receive limit, so buffered replies work too; the
// request-body cap must not be mistaken for a response cap.
func TestHTTPProxyRelayAcrossPluginProcess(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "relayprocess")
	if output, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./testdata/relayprocess").CombinedOutput(); err != nil {
		t.Fatalf("build relay process: %v\n%s", err, output)
	}
	raw, err := exec.CommandContext(t.Context(), binary, "manifest").Output()
	if err != nil {
		t.Fatalf("read executable manifest: %v", err)
	}
	manifest := &pluginv1.PluginManifest{}
	if err := protojson.Unmarshal(raw, manifest); err != nil {
		t.Fatal(err)
	}
	host := pluginhost.NewHost(pluginhost.Config{Logger: hclog.NewNullLogger()})
	t.Cleanup(func() { _ = host.Stop(7) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for restart := range 2 {
		client, err := host.Start(ctx, pluginhost.StartRequest{InstallationID: 7, BinaryPath: binary, Manifest: manifest})
		if err != nil {
			t.Fatal(err)
		}
		proxy := NewHTTPProxy(processRelayService{client: client, manifest: manifest}, profileTestInstallationStore{})
		for _, tc := range []struct {
			path, byteRange string
			status, bytes   int
		}{
			{"/stream", "", http.StatusOK, 5 << 20},
			{"/stream", "bytes=1-2", http.StatusPartialContent, 2},
			{"/buffer", "", http.StatusOK, 5 << 20},
		} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v2/plugin-content/plugins/7"+tc.path, nil).WithContext(ctx)
			req.Header.Set("Range", tc.byteRange)
			proxy.serveRoute(rec, req, 7, true, false)
			if rec.Code != tc.status || (tc.bytes > 0 && rec.Body.Len() != tc.bytes) {
				t.Fatalf("restart=%d path=%s range=%q: status=%d bytes=%d; want %d/%d", restart, tc.path, tc.byteRange, rec.Code, rec.Body.Len(), tc.status, tc.bytes)
			}
			if tc.byteRange != "" && rec.Header().Get("Content-Range") != "bytes 1-2/5242880" {
				t.Fatalf("range response changed through the host: %v", rec.Header())
			}
		}
		if err := host.Stop(7); err != nil {
			t.Fatal(err)
		}
	}
}

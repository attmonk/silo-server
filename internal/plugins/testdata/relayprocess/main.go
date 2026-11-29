package main

import (
	"context"
	_ "embed"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"
)

//go:embed manifest.json
var manifestJSON []byte

const mediaBytes = 5 << 20

type routesServer struct {
	pluginv1.UnimplementedHttpRoutesServer
	target string
	body   string
}

func (s *routesServer) Handle(_ context.Context, request *pluginv1.HandleHTTPRequest) (*pluginv1.HandleHTTPResponse, error) {
	if request.GetPath() == "/buffer" {
		return &pluginv1.HandleHTTPResponse{StatusCode: http.StatusOK, Body: []byte(s.body)}, nil
	}
	return &pluginv1.HandleHTTPResponse{StatusCode: http.StatusOK, Headers: map[string]string{"X-Silo-Relay-URL": s.target}}, nil
}

func main() {
	body := strings.Repeat("x", mediaBytes)
	producer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "media.mp4", time.Time{}, strings.NewReader(body))
	}))
	defer producer.Close()
	runtime.ServeManifest(manifestJSON, "", runtime.CapabilityServers{HttpRoutes: &routesServer{target: producer.URL, body: body}})
}

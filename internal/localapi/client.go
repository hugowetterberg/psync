package localapi

import (
	"context"
	"net"
	"net/http"

	"github.com/hugowetterberg/psync/internal/gen/psync/local/v1/localv1connect"
)

// BaseURL is the base URL clients use on the socket. The host is ignored,
// since every request goes to the socket.
const BaseURL = "http://psync.local"

// MaxMessageBytes caps local API messages. Connect has no default limit.
const MaxMessageBytes = 16 << 20

// HTTPClient returns an HTTP client that sends every request to the unix
// socket at socketPath.
func HTTPClient(socketPath string) *http.Client {
	var d net.Dialer

	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", socketPath)
			},
		},
	}
}

// Clients holds a client for each local API service.
type Clients struct {
	Daemon  localv1connect.DaemonServiceClient
	Peers   localv1connect.PeerServiceClient
	Rules   localv1connect.RuleServiceClient
	Status  localv1connect.StatusServiceClient
	Folders localv1connect.FolderServiceClient
}

// NewClients creates local API clients for the daemon at socketPath.
func NewClients(socketPath string) Clients {
	hc := HTTPClient(socketPath)

	return Clients{
		Daemon:  localv1connect.NewDaemonServiceClient(hc, BaseURL),
		Peers:   localv1connect.NewPeerServiceClient(hc, BaseURL),
		Rules:   localv1connect.NewRuleServiceClient(hc, BaseURL),
		Status:  localv1connect.NewStatusServiceClient(hc, BaseURL),
		Folders: localv1connect.NewFolderServiceClient(hc, BaseURL),
	}
}

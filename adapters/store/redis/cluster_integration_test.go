//go:build integration

package redis

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/mdelapenya/tlscert"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/skosovsky/contexty/internal/storetest"
	"github.com/skosovsky/contexty/testutil"
)

// Three actual Redis nodes share a container network; the host dialer maps their
// advertised ports through Docker Desktop. All key/slot routing stays real.
func TestIntegrationStoreCluster(t *testing.T) {
	for _, image := range redisImages {
		t.Run(image[:23], func(t *testing.T) { runIntegrationStoreCluster(t, image) })
	}
}

func runIntegrationStoreCluster(t *testing.T, image string) {
	requireDocker(t)
	ctx := context.Background()
	dir := t.TempDir()
	ca := tlscert.SelfSignedFromRequest(
		tlscert.Request{Host: "localhost", Name: "ca", SubjectCommonName: "fixture CA", IsCA: true, ParentDir: dir},
	)
	require.NotNil(t, ca)
	cert := tlscert.SelfSignedFromRequest(
		tlscert.Request{
			Host:              "localhost",
			Name:              "node",
			IPAddresses:       []net.IP{net.IPv4(127, 0, 0, 1)},
			SubjectCommonName: "localhost",
			Parent:            ca,
			ParentDir:         dir,
		},
	)
	require.NotNil(t, cert)
	config := &tls.Config{
		MinVersion:   tls.VersionTLS12,
		ServerName:   "localhost",
		RootCAs:      ca.TLSConfig().RootCAs,
		Certificates: cert.TLSConfig().Certificates,
	}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{

		Image: image,
		Files: []testcontainers.ContainerFile{
			{HostFilePath: ca.CertPath, ContainerFilePath: "/tmp/ca.crt", FileMode: 0600},
			{HostFilePath: cert.CertPath, ContainerFilePath: "/tmp/node.crt", FileMode: 0600},
			{HostFilePath: cert.KeyPath, ContainerFilePath: "/tmp/node.key", FileMode: 0600},
		},
		ExposedPorts: []string{"7000/tcp", "7001/tcp", "7002/tcp"},
		Cmd: []string{"sh", "-c", `
set -eu
cli() { redis-cli --tls --cacert /tmp/ca.crt --cert /tmp/node.crt --key /tmp/node.key "$@"; }
for port in 7000 7001 7002; do
  mkdir -p /tmp/node-$port
  redis-server --port 0 --tls-port "$port" --bind 0.0.0.0 --tls-cluster yes --tls-auth-clients yes \
    --tls-cert-file /tmp/node.crt --tls-key-file /tmp/node.key --tls-ca-cert-file /tmp/ca.crt --cluster-enabled yes --cluster-config-file /tmp/node-$port/nodes.conf --appendonly no --daemonize yes
done
until cli -p 7002 ping >/dev/null 2>&1; do sleep 0.1; done
cli --cluster create 127.0.0.1:7000 127.0.0.1:7001 127.0.0.1:7002 --cluster-replicas 0 --cluster-yes
until cli -p 7000 cluster info | grep -q cluster_state:ok; do sleep 0.1; done
echo cluster-ready
tail -f /dev/null`},
		WaitingFor: wait.ForAll(
			wait.ForLog("cluster-ready"),
			wait.ForMappedPort("7000/tcp"),
			wait.ForMappedPort("7001/tcp"),
			wait.ForMappedPort("7002/tcp"),
		).WithDeadline(time.Minute),
		Started: true,
	})
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)
	host, err := container.Host(ctx)
	require.NoError(t, err)
	addresses := make(map[string]string)
	var seeds []string
	for _, port := range []string{"7000", "7001", "7002"} {
		mapped, mapErr := container.MappedPort(ctx, port+"/tcp")
		require.NoError(t, mapErr)
		addresses[port] = net.JoinHostPort(host, mapped.Port())
		seeds = append(seeds, addresses[port])
	}
	opts := &goredis.ClusterOptions{Addrs: seeds, MaxRedirects: 3, MaxRetries: -1, Protocol: 3,
		Dialer: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, splitErr := net.SplitHostPort(address)
			if splitErr != nil {
				return nil, splitErr
			}
			if mapped, ok := addresses[port]; ok {
				address = mapped
			}
			return (&tls.Dialer{Config: config, NetDialer: &net.Dialer{Timeout: 5 * time.Second}}).DialContext(
				ctx,
				network,
				address,
			)
		}}
	client := goredis.NewClusterClient(opts)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	t.Run("published and CAS", func(t *testing.T) {
		checkRedis(t, client)
		peerOptions := *opts
		peerOptions.Protocol = 2
		peer := goredis.NewClusterClient(&peerOptions)
		defer peer.Close()
		info, infoErr := peer.ClientInfo(ctx).Result()
		require.NoError(t, infoErr)
		require.Equal(t, 2, info.Resp)
		t.Logf("second writer RESP%d", info.Resp)
		storetest.Writers(t, New(client), New(peer))
		storetest.SummaryCAS(t, New(client), New(peer))
	})
	store := New(client, WithKeyPrefix("host:{untrusted-prefix}"))
	slots := make(map[int64]bool)
	keys := make(map[string]bool)
	for _, id := range []string{"ordinary", "{ordinary}", "用户:Δ", "a:b", "a}{b", ""} {
		// Arrange: hostile identifiers still generate two keys in one slot.
		versionSlot, slotErr := client.ClusterKeySlot(ctx, store.verKey(id)).Result()
		require.NoError(t, slotErr)
		payloadSlot, slotErr := client.ClusterKeySlot(ctx, store.dataKey(id)).Result()
		require.NoError(t, slotErr)
		// Act / Assert: conformance performs real multi-key Lua, CAS and atomic batches.
		require.Equal(t, versionSlot, payloadSlot)
		require.False(t, keys[store.verKey(id)])
		keys[store.verKey(id)] = true
		slots[versionSlot] = true
		t.Run(id, func(t *testing.T) {
			testutil.CheckStateStore(t, store, id)
		})
	}
	require.Greater(t, len(slots), 1, "conversations must not be forced into one slot")
}

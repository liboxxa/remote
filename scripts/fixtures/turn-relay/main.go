// Run a private TURN relay for the emulator integration test.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/liboxxa/romate/internal/rendezvous"
	"github.com/pion/logging"
	"github.com/pion/turn/v5"
)

func main() {
	listen := flag.String("listen", "", "private IPv4 and port on the test host")
	flag.Parse()
	addr, err := netip.ParseAddrPort(*listen)
	if err != nil || !addr.Addr().Is4() || !addr.Addr().IsPrivate() || addr.Port() == 0 {
		log.Fatal("-listen requires a private IPv4 address and fixed port")
	}
	secret := os.Getenv("ROMATE_TURN_SECRET")
	if !rendezvous.ValidToken(secret, 32) {
		log.Fatal("ROMATE_TURN_SECRET must be an unpadded base64url encoding of 32 random bytes")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := relay(ctx, addr, secret); err != nil {
		log.Fatal(err)
	}
}

func relay(ctx context.Context, addr netip.AddrPort, secret string) error {
	var config net.ListenConfig
	udp, err := config.ListenPacket(ctx, "udp4", addr.String())
	if err != nil {
		return err
	}
	defer udp.Close()
	tcp, err := config.Listen(ctx, "tcp4", addr.String())
	if err != nil {
		return err
	}
	defer tcp.Close()
	local := net.IP(addr.Addr().AsSlice())
	permission := func(_ net.Addr, peer net.IP) bool { return peer.Equal(local) }
	generator := func() *turn.RelayAddressGeneratorStatic {
		return &turn.RelayAddressGeneratorStatic{RelayAddress: local, Address: addr.Addr().String()}
	}
	logs := logging.NewDefaultLoggerFactory()
	server, err := turn.NewServer(turn.ServerConfig{
		Realm:         "romate-emulator",
		LoggerFactory: logs,
		AuthHandler:   turn.LongTermTURNRESTAuthHandler(secret, logs.NewLogger("turn")),
		PacketConnConfigs: []turn.PacketConnConfig{{PacketConn: udp,
			RelayAddressGenerator: generator(), PermissionHandler: permission}},
		ListenerConfigs: []turn.ListenerConfig{{Listener: tcp,
			RelayAddressGenerator: generator(), PermissionHandler: permission}},
	})
	if err != nil {
		return err
	}
	log.Printf("TURN emulator fixture listening on %s (UDP/TCP)", addr)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	active := 0
	for {
		select {
		case <-ctx.Done():
			err := server.Close()
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		case <-tick.C:
			count := server.AllocationCount()
			if count != active {
				log.Printf("TURN allocations: %d", count)
				active = count
			}
		}
	}
}

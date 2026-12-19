package iosnative

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"sync"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/tunnel"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv6"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// mediaTunnel is a private userspace CoreDeviceProxy tunnel with UDP support.
// The shared go-ios tunnel only forwards TCP, which is enough for RSD/RPC
// services but cannot receive the display service's RTP stream. Keeping our own
// extra tunnel lets video flow without touching the shared tunnel process.
type mediaTunnel struct {
	conn     io.ReadWriteCloser
	stack    *stack.Stack
	nicID    tcpip.NICID
	listener net.Listener
	rsdConn  *ios.RsdService

	serverAddress string
	clientIP      net.IP

	closeOnce sync.Once
	device    ios.DeviceEntry
}

type mediaTunnelParams struct {
	ServerAddress    string `json:"serverAddress"`
	ServerRSDPort    int    `json:"serverRSDPort"`
	ClientParameters struct {
		Address string `json:"address"`
		Netmask string `json:"netmask"`
		Mtu     uint64 `json:"mtu"`
	} `json:"clientParameters"`
}

func exchangeMediaTunnelParameters(stream io.ReadWriter) (mediaTunnelParams, error) {
	rq, err := json.Marshal(map[string]interface{}{
		"type": "clientHandshakeRequest",
		"mtu":  1280,
	})
	if err != nil {
		return mediaTunnelParams{}, err
	}
	buf := make([]byte, 0, len("CDTunnel\x00")+1+len(rq))
	buf = append(buf, []byte("CDTunnel\x00")...)
	buf = append(buf, byte(len(rq)))
	buf = append(buf, rq...)
	if _, err := stream.Write(buf); err != nil {
		return mediaTunnelParams{}, err
	}

	headerBytes := make([]byte, len("CDTunnel")+2)
	if _, err := io.ReadFull(stream, headerBytes); err != nil {
		return mediaTunnelParams{}, fmt.Errorf("read handshake header: %w", err)
	}
	bodyLen := int(headerBytes[len(headerBytes)-1])
	body := make([]byte, bodyLen)
	if _, err := io.ReadFull(stream, body); err != nil {
		return mediaTunnelParams{}, fmt.Errorf("read handshake body: %w", err)
	}
	var params mediaTunnelParams
	if err := json.Unmarshal(body, &params); err != nil {
		return mediaTunnelParams{}, fmt.Errorf("parse handshake body: %w", err)
	}
	if params.ServerAddress == "" || params.ServerRSDPort == 0 || params.ClientParameters.Address == "" {
		return mediaTunnelParams{}, errors.New("tunnel handshake response is incomplete")
	}
	return params, nil
}

// The lockdown tunnel is a raw TCP stream of back-to-back IPv6 packets. gVisor's
// link endpoint assumes one Read is one packet, so reads must be reframed by the
// IPv6 payload length or coalesced packets are dropped.
type mediaFramedIPv6Reader struct {
	br *bufio.Reader
}

func (r *mediaFramedIPv6Reader) Read(p []byte) (int, error) {
	const headerLen = 40
	if len(p) < headerLen {
		return 0, fmt.Errorf("framed IPv6 buffer too small: %d", len(p))
	}
	if _, err := io.ReadFull(r.br, p[:headerLen]); err != nil {
		return 0, err
	}
	if p[0]>>4 != 6 {
		return 0, fmt.Errorf("framed IPv6 stream desynced: version %d", p[0]>>4)
	}
	payloadLen := int(binary.BigEndian.Uint16(p[4:6]))
	total := headerLen + payloadLen
	if total > len(p) {
		return 0, fmt.Errorf("framed IPv6 packet of %d bytes exceeds buffer %d", total, len(p))
	}
	if _, err := io.ReadFull(r.br, p[headerLen:total]); err != nil {
		return 0, err
	}
	return total, nil
}

type mediaFramedIPv6Conn struct {
	io.WriteCloser
	reader *mediaFramedIPv6Reader
}

func newMediaFramedIPv6Conn(conn io.ReadWriteCloser) *mediaFramedIPv6Conn {
	return &mediaFramedIPv6Conn{WriteCloser: conn, reader: &mediaFramedIPv6Reader{br: bufio.NewReader(conn)}}
}

func (c *mediaFramedIPv6Conn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func openMediaTunnel(device ios.DeviceEntry) (*mediaTunnel, error) {
	conn, err := ios.ConnectToService(device, "com.apple.internal.devicecompute.CoreDeviceProxy")
	if err != nil {
		return nil, fmt.Errorf("connect CoreDeviceProxy: %w", err)
	}
	params, err := exchangeMediaTunnelParameters(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	mtu := uint32(params.ClientParameters.Mtu)
	if mtu == 0 {
		mtu = 1280
	}
	endpoint, err := tunnel.RWCEndpointNew(newMediaFramedIPv6Conn(conn), mtu, 0)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	netStack := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv6.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	nicID := tcpip.NICID(netStack.UniqueID())
	if err := netStack.CreateNIC(nicID, endpoint); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("create tunnel NIC: %v", err)
	}
	clientIP := net.ParseIP(params.ClientParameters.Address).To16()
	if clientIP == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("invalid tunnel client address %q", params.ClientParameters.Address)
	}
	addr := tcpip.AddrFromSlice(clientIP).WithPrefix()
	addr.PrefixLen = 64
	if err := netStack.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
		Protocol:          ipv6.ProtocolNumber,
		AddressWithPrefix: addr,
	}, stack.AddressProperties{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("assign tunnel address: %v", err)
	}
	netStack.SetRouteTable([]tcpip.Route{{
		Destination: header.IPv6EmptySubnet,
		NIC:         nicID,
	}})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		netStack.Close()
		_ = conn.Close()
		return nil, err
	}
	t := &mediaTunnel{
		conn:          conn,
		stack:         netStack,
		nicID:         nicID,
		listener:      listener,
		serverAddress: params.ServerAddress,
		clientIP:      clientIP,
	}
	go t.acceptLoop()

	probe := device
	probe.Address = params.ServerAddress
	probe.UserspaceTUN = true
	probe.UserspaceTUNHost = "127.0.0.1"
	probe.UserspaceTUNPort = listener.Addr().(*net.TCPAddr).Port
	rsdConn, err := ios.NewWithAddrPortDevice(params.ServerAddress, params.ServerRSDPort, probe)
	if err != nil {
		_ = t.Close()
		return nil, fmt.Errorf("connect RSD through media tunnel: %w", err)
	}
	handshake, err := rsdConn.Handshake()
	if err != nil {
		_ = rsdConn.Close()
		_ = t.Close()
		return nil, fmt.Errorf("RSD handshake through media tunnel: %w", err)
	}
	t.rsdConn = &rsdConn
	probe.Rsd = handshake
	t.device = probe
	return t, nil
}

func (t *mediaTunnel) deviceEntry() ios.DeviceEntry { return t.device }

func (t *mediaTunnel) hostAddress() string { return t.clientIP.String() }

func (t *mediaTunnel) acceptLoop() {
	for {
		client, err := t.listener.Accept()
		if err != nil {
			return
		}
		go t.handleTCPConn(client)
	}
}

func (t *mediaTunnel) handleTCPConn(client net.Conn) {
	defer client.Close()
	preamble := make([]byte, 20)
	if _, err := io.ReadFull(client, preamble); err != nil {
		return
	}
	remote := tcpip.FullAddress{
		NIC:  t.nicID,
		Addr: tcpip.AddrFromSlice(preamble[:16]),
		Port: uint16(binary.LittleEndian.Uint32(preamble[16:20])),
	}
	remoteConn, err := gonet.DialContextTCP(context.Background(), t.stack, remote, ipv6.ProtocolNumber)
	if err != nil {
		return
	}
	defer remoteConn.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(remoteConn, client)
		_ = remoteConn.CloseWrite()
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, remoteConn)
		done <- struct{}{}
	}()
	<-done
	_ = client.Close()
	_ = remoteConn.Close()
}

func (t *mediaTunnel) bindUDP() (*gonet.UDPConn, int, error) {
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		port := 50000 + rand.Intn(15000)
		var wq waiter.Queue
		ep, terr := t.stack.NewEndpoint(udp.ProtocolNumber, ipv6.ProtocolNumber, &wq)
		if terr != nil {
			lastErr = fmt.Errorf("create UDP endpoint: %v", terr)
			continue
		}
		// The first keyframe arrives as a burst tens of packets large; the
		// default 32 KiB endpoint queue drops most of it.
		ep.SocketOptions().SetReceiveBufferSize(4<<20, false)
		if err := ep.Bind(tcpip.FullAddress{
			NIC:  t.nicID,
			Addr: tcpip.AddrFromSlice(t.clientIP),
			Port: uint16(port),
		}); err != nil {
			ep.Close()
			lastErr = fmt.Errorf("bind UDP: %v", err)
			continue
		}
		return gonet.NewUDPConn(&wq, ep), port, nil
	}
	return nil, 0, lastErr
}

func (t *mediaTunnel) Close() error {
	var err error
	t.closeOnce.Do(func() {
		if t.listener != nil {
			_ = t.listener.Close()
		}
		if t.rsdConn != nil {
			_ = t.rsdConn.Close()
		}
		if t.stack != nil {
			t.stack.Close()
		}
		if t.conn != nil {
			err = t.conn.Close()
		}
	})
	return err
}

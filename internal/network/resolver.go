// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package network

import (
	"fmt"
	"net"
	"strings"
)

// DockerEmbeddedDNS is the address of Docker's embedded DNS server, the only
// loopback resolver that answers inside the gateway container.
const DockerEmbeddedDNS = "127.0.0.11"

// PastaHostDNS is the link-local address on which rootless Podman's pasta
// network forwards DNS to the host's resolver.
const PastaHostDNS = "169.254.1.1"

// NormalizeResolver returns value as a canonical IPv4 address the gateway can
// forward DNS lookups to. The gateway only uses IPv4 resolvers, and the
// unspecified, broadcast, and multicast addresses cannot answer a query.
// Loopback addresses resolve inside the gateway, where only Docker's embedded
// DNS answers: 127.0.0.1 is the gateway's own dnsmasq, and host stubs such as
// systemd-resolved's 127.0.0.53 do not exist there.
func NormalizeResolver(value string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(value))
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("resolver must be an IPv4 address, got %q", value)
	}
	v4 := ip.To4()
	if v4.IsUnspecified() || v4.Equal(net.IPv4bcast) || v4.IsMulticast() {
		return "", fmt.Errorf("resolver %s cannot answer DNS queries", v4)
	}
	if v4.IsLoopback() && v4.String() != DockerEmbeddedDNS {
		return "", fmt.Errorf("resolver %s is a loopback address inside the gateway; use %s for Docker's embedded DNS or a non-loopback address", v4, DockerEmbeddedDNS)
	}
	return v4.String(), nil
}

// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package preflight

import (
	"context"
	"fmt"
	"net"
)

func portFree(name string, port int, listen func(network, addr string) (net.Listener, error)) Check {
	return func(context.Context) Result {
		// Probe loopback and wildcard: on macOS (BSD semantics) a wildcard
		// bind succeeds even when another process listens on 127.0.0.1.
		for _, addr := range []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf(":%d", port)} {
			l, err := listen("tcp", addr)
			if err != nil {
				return Result{
					Name:    name,
					Message: fmt.Sprintf("port %d occupé", port),
					Fix:     fmt.Sprintf("Libérez le port %d (lsof -i :%d) ou changez-le dans la configuration.", port, port),
				}
			}
			_ = l.Close()
		}
		return Result{Name: name, OK: true, Message: fmt.Sprintf("port %d libre", port)}
	}
}

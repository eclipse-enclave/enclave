// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"fmt"
	"strconv"

	"enclave/internal/config"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/util"
)

// hostPortHolder is swapped in tests to simulate held host ports.
var hostPortHolder = util.HostPortHolder

// applyCallbackPorts publishes the tool's loopback callback ports
// (sandbox.callbackPorts) as 127.0.0.1:P:P and records them for loopback
// forwarding, so a redirect the host browser sends to 127.0.0.1:P reaches the
// listener the tool binds to the container's loopback. Unlike provider
// oauthPorts this does not depend on detected auth state: an IDE such as Theia
// signs in at any time and keeps its tokens where Enclave cannot see them.
// Shell and admin sessions do not start the tool and publish nothing, so they
// do not hold fixed ports other sessions need.
func (r *Runtime) applyCallbackPorts() {
	r.callbackPorts = nil
	r.callbackPortEnv = nil
	if r.run.Shell || r.run.Admin {
		return
	}
	for _, cfg := range r.profile.CallbackPorts {
		port, ok := r.publishCallbackPort(cfg)
		if !ok {
			continue
		}
		r.callbackPorts = append(r.callbackPorts, port)
		if cfg.PortEnv != "" {
			r.callbackPortEnv = append(r.callbackPortEnv, cfg.PortEnv+"="+port)
		}
	}
}

// publishCallbackPort returns the host and container port used for cfg, or
// false when the port is skipped. A user -p mapping of the exact port is kept
// as is. Otherwise the declared port is used when it is free on the host; a
// nextFree entry then tries the following CallbackPortSearchRange ports, which
// the tool learns through its portEnv. Each candidate takes the port hint lock
// as automatic OAuth port hints do, so sessions starting at the same time do
// not pick the same port. A port whose lock another starting session holds
// counts as taken: waiting for it could deadlock with a session that declares
// the same ports in another order.
func (r *Runtime) publishCallbackPort(cfg model.CallbackPortConfig) (string, bool) {
	declared := strconv.Itoa(cfg.Port)
	if _, _, exact := util.PortMappingState(r.run.Ports, declared); exact {
		logx.Infof("Callback port %s for %s uses the existing -p mapping", declared, cfg.Label)
		return declared, true
	}

	last := cfg.Port
	if cfg.OnConflict == model.CallbackPortConflictNextFree {
		last = min(cfg.Port+model.CallbackPortSearchRange, 65535)
	}
	reason := "it is already mapped to another port"
	for candidate := cfg.Port; candidate <= last; candidate++ {
		port := strconv.Itoa(candidate)
		if hasHost, hasContainer, _ := util.PortMappingState(r.run.Ports, port); hasHost || hasContainer {
			continue
		}
		release, ok := r.tryPortHintLock(port)
		if !ok {
			if candidate == cfg.Port {
				reason = "another session that is starting is about to publish it"
			}
			continue
		}
		holder, err := hostPortHolder(util.DefaultPortHostIP, port)
		if err == nil && holder != "" {
			err = fmt.Errorf("host port %s is already in use on %s", port, holder)
		}
		if err != nil {
			release()
			if candidate == cfg.Port {
				reason = err.Error()
			}
			continue
		}
		r.releasePortHintLocks = append(r.releasePortHintLocks, release)
		r.run.Ports = append(r.run.Ports, port)
		if candidate == cfg.Port {
			logx.Infof("Publishing callback port %s for %s", port, cfg.Label)
		} else {
			logx.Warnf("Callback port %s for %s is taken (%s); using %s instead (%s=%s). Sign-ins registered for port %s may reject the new redirect URI; `enclave ps` lists sessions that publish ports",
				declared, cfg.Label, reason, port, cfg.PortEnv, port, declared)
		}
		return port, true
	}

	if cfg.OnConflict == model.CallbackPortConflictNextFree {
		logx.Warnf("Not publishing callback port for %s: no free port in %s-%d (%s); its sign-in callbacks will not reach this session",
			cfg.Label, declared, last, reason)
	} else {
		logx.Warnf("Not publishing callback port %s for %s: %s; its sign-in callbacks will not reach this session (`enclave ps` lists sessions that publish ports)",
			declared, cfg.Label, reason)
	}
	return "", false
}

// tryPortHintLock takes the port hint lock without waiting and reports false
// while another session holds it. A failure to take the lock does not stop
// the start, as for acquirePortHintLock.
func (r *Runtime) tryPortHintLock(port string) (func(), bool) {
	release, ok, err := util.TryAcquireFileLock(config.HostPortHintLockPath(r.host.Home, port))
	if err != nil {
		logx.Debugf("Failed to acquire the port hint lock for %s: %v", port, err)
		return func() {}, true
	}
	return release, ok
}

// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"enclave/internal/backend"
	"enclave/internal/config"
	"enclave/internal/devcontainer"
	"enclave/internal/gateway/tlsstore"
	"enclave/internal/logx"
	"enclave/internal/model"
	"enclave/internal/mounts"
	"enclave/internal/network"
	"enclave/internal/policy"
	"enclave/internal/termtint"
	"enclave/internal/util"
)

type Runtime struct {
	paths                 model.Paths
	host                  model.Host
	project               model.Project
	profile               model.Profile
	handler               model.RuntimeHandler
	run                   model.RunOptions
	auth                  model.AuthOptions
	build                 model.BuildOptions
	runSources            model.RunOptionSources
	cliPassEnv            map[string]bool
	yoloEnabled           bool
	validatedDirs         []string
	validatedReadonlyDirs []string
	devcontainer          *model.DevcontainerConfig
	features              []model.Extension
	userCommandMount      *model.UserCommandMount
	provenance            map[string]any
	ideBridgePorts        []string
	callbackPorts         []string // loopback callback ports published for this session
	callbackPortEnv       []string // portEnv entries telling the tool its callback ports
	projectDir            string
	containerUser         string
	containerHome         string
	remoteUserWarned      bool
	userExistsCache       map[string]bool
	sessionName           string // cached resolved session name
	configSourceDir       string // host path to config-generated dir, set when config-source is active
	configVolSuffix       string // cached config-store suffix for the current execution
	configVolReady        bool   // whether configVolSuffix has been initialized for this execution
	policyResolved        bool
	policyResult          policy.ResolveResult
	policyErr             error
	// releaseHostOverrides maps a secret id to the hosts that replace its
	// declared release hosts, resolved from serviceAuth.hostsFromCredential.
	// Populated during auth setup, before the effective policy is resolved and
	// cached, so the replacement host reaches the allow set too.
	releaseHostOverrides map[string][]string
	backend              backend.Backend
	// releaseImageInboxLock releases the image inbox lock that an
	// inbox-enabled start holds from creating the inbox until its container
	// exists; nil while not held.
	releaseImageInboxLock func()
	// releasePortHintLocks holds the release of the port hint lock for each
	// port the session auto-mapped; see acquirePortHintLock.
	releasePortHintLocks []func()
	// skippedPortHints lists the hinted ports that applyPortHints left
	// unmapped because they are in use on the host.
	skippedPortHints []string
}

type ExecutionContext struct {
	ContainerName  string
	Mounts         []backend.Mount
	ProtectedFiles []string
	MustNotCreate  map[string]string
	Stores         []backend.PersistentStore
	Env            []string
	Network        backend.NetworkPolicy
	Ports          []backend.PortMapping
	Secrets        []backend.SecretRelease
	AuthSync       *backend.AuthSyncSpec
	Cleanup        func()
	RunCtx         model.RunContext
}

type mountAccumulator struct {
	protectedFiles []string
	mustNotCreate  map[string]string
	mounts         []backend.Mount
	stores         []backend.PersistentStore
	env            []string
}

type preparedVolumes struct {
	Stores        storeSet
	AuthState     model.AuthState
	SecretMapping SecretMapping
	AuthSync      *backend.AuthSyncSpec
	Cleanup       func()
}

type noopRuntimeHandler struct{}

const defaultConfigKey = "default"

func newMountAccumulator(mounts []backend.Mount, env []string) *mountAccumulator {
	return &mountAccumulator{mounts: mounts, env: env}
}

func (m *mountAccumulator) AddMount(mount backend.Mount) {
	m.mounts = append(m.mounts, mount)
}

func (m *mountAccumulator) AddEnv(key string, value string) {
	if key == "" {
		return
	}
	m.env = append(m.env, key+"="+value)
}

func (m *mountAccumulator) AddStore(store backend.PersistentStore) {
	m.stores = append(m.stores, store)
}

func (m *mountAccumulator) Mounts() []backend.Mount {
	return m.mounts
}

func (m *mountAccumulator) Stores() []backend.PersistentStore {
	return m.stores
}

func (m *mountAccumulator) Env() []string {
	return m.env
}

func (m *mountAccumulator) MountsPtr() *[]backend.Mount {
	return &m.mounts
}

func (m *mountAccumulator) EnvPtr() *[]string {
	return &m.env
}

func (noopRuntimeHandler) PortHints(model.RunContext) []string { return nil }

func (noopRuntimeHandler) LoopbackPorts(model.RunContext) []string { return nil }

func (noopRuntimeHandler) ValidateRun(model.RunContext) error { return nil }

func New(cfg model.RuntimeConfig) *Runtime {
	projectDir := cfg.Project.Dir
	if cfg.Devcontainer != nil && strings.TrimSpace(cfg.Devcontainer.WorkspaceFolder) != "" {
		projectDir = strings.TrimSpace(cfg.Devcontainer.WorkspaceFolder)
	}
	return &Runtime{
		paths:                 cfg.Paths,
		host:                  cfg.Host,
		project:               cfg.Project,
		profile:               cfg.Profile,
		handler:               resolveHandler(cfg.Handler),
		run:                   cfg.Run,
		auth:                  cfg.Auth,
		build:                 cfg.Build,
		runSources:            cfg.RunSources,
		cliPassEnv:            cfg.CLIPassEnv,
		yoloEnabled:           cfg.YoloEnabled,
		validatedDirs:         cfg.ValidatedDirs,
		validatedReadonlyDirs: cfg.ValidatedReadonlyDirs,
		devcontainer:          cfg.Devcontainer,
		features:              cfg.Features,
		userCommandMount:      cfg.UserCommandMount,
		provenance:            cfg.Provenance,
		projectDir:            projectDir,
		containerUser:         model.ContainerUser,
		containerHome:         model.ContainerHome,
	}
}

func (r *Runtime) SetBackend(be backend.Backend) {
	r.backend = be
}

func resolveHandler(handler model.RuntimeHandler) model.RuntimeHandler {
	if handler != nil {
		return handler
	}
	return noopRuntimeHandler{}
}

func (r *Runtime) Execute() error {
	releaseStartLock, err := r.acquireSessionStartLock()
	if err != nil {
		return err
	}
	defer releaseStartLock()

	ctx, err := r.prepareExecution()
	if err != nil {
		return err
	}
	if ctx.Cleanup != nil {
		defer ctx.Cleanup()
	}
	runCtx, stop := interruptContext()
	defer stop()
	// The backend syncs auth files from the config store to the shared auth
	// store after the container exits, per the request's AuthSync intent.
	return r.runContainer(runCtx, ctx, releaseStartLock)
}

// acquireSessionStartLock returns a function that releases the session-start
// lock and the locks that prepareExecution takes after it: the image inbox
// lock of an inbox-enabled start, and the port hint locks for the ports the
// session auto-maps.
func (r *Runtime) acquireSessionStartLock() (func(), error) {
	lockPath := config.HostLockPath(r.host.Home, r.sessionStartLockName())
	release, err := util.AcquireFileLock(lockPath, logWaitingForSessionStart)
	if err != nil {
		return nil, fmt.Errorf("acquire session start lock: %w", err)
	}
	return func() {
		for _, releasePortHintLock := range r.releasePortHintLocks {
			releasePortHintLock()
		}
		if r.releaseImageInboxLock != nil {
			r.releaseImageInboxLock()
		}
		release()
	}, nil
}

func logWaitingForSessionStart() {
	logx.Infof("Waiting for another enclave session to finish starting.")
}

// Named sessions also share the project/tool gateway config bundle, and
// explicit numeric names can collide with automatic allocation. Keep all
// starts in that scope serialized until the container is running.
func (r *Runtime) sessionStartLockName() string {
	return "session-start-" + util.HashString(r.baseContainerName()) + ".lock"
}

func (r *Runtime) prepareExecution() (*ExecutionContext, error) {
	config.WriteProjectMarkers(r.host.Home, r.project.Hash, r.project.RealDir)
	baseContainerName := r.baseContainerName()
	var containerName string
	if r.run.Background || r.run.SessionName != "" {
		sessionContainerName := r.containerName()
		if r.containerExists(sessionContainerName) {
			if r.containerIsRunning(sessionContainerName) {
				return nil, fmt.Errorf("session %s already running; stop it first with: %s stop %s", sessionContainerName, model.AppName, r.resolvedSessionName())
			}
			logx.Infof("Removing stopped container: %s", sessionContainerName)
			r.removeStoppedSession(sessionContainerName)
		}
		containerName = sessionContainerName
	} else {
		containerName = r.foregroundContainerName(baseContainerName)
	}
	r.removeStaleGateway(containerName)
	r.stopExitedSessionGateways()
	r.setConfigVolumeSuffix(containerName, baseContainerName)

	r.resolveContainerUser()
	r.ideBridgePorts = discoverIdeBridgePorts(r.host.Home)
	r.ideBridgePorts = mergeBridgePorts(r.ideBridgePorts, r.run.BridgePorts)
	mountArgs, gitIdentity, err := r.prepareMounts()
	if err != nil {
		return nil, err
	}
	projectEnv := r.envFileValues()
	sessionEnv := append(append([]string{}, mountArgs.Env()...), projectEnv...)
	if err := validateGitIdentity(gitIdentity, sessionEnv); err != nil {
		return nil, err
	}
	r.logContainerStart(containerName, baseContainerName)
	r.warnPostStartInteractive()
	prepared, err := r.prepareVolumes(containerName, baseContainerName, mountArgs)
	if err != nil {
		return nil, err
	}
	r.logEnvFileLoaded(projectEnv)
	runCtx := r.prepareRunContext(prepared.AuthState)
	r.applyPortHints(&runCtx)
	r.applyDevcontainerPorts()
	r.applyProfilePorts()
	r.applyFeaturePorts()
	r.applyCallbackPorts()
	runCtx.Run = r.run
	if err := r.handler.ValidateRun(runCtx); err != nil {
		return nil, err
	}
	networkResult, err := newNetworkManager(r).Prepare(containerName, prepared.AuthState, prepared.SecretMapping)
	if err != nil {
		if prepared.Cleanup != nil {
			prepared.Cleanup()
		}
		return nil, err
	}
	env := append([]string{}, mountArgs.Env()...)
	env = append(env, networkResult.Env...)
	env = append(env, r.callbackPortEnv...)
	env = append(env, projectEnv...)
	cleanup := mergeCleanup(prepared.Cleanup, networkResult.Cleanup)
	return &ExecutionContext{
		ContainerName:  containerName,
		Mounts:         mountArgs.Mounts(),
		ProtectedFiles: append([]string(nil), mountArgs.protectedFiles...),
		MustNotCreate:  mountArgs.mustNotCreate,
		Stores:         mountArgs.Stores(),
		Env:            env,
		Network:        networkResult.Network,
		Ports:          networkResult.Ports,
		Secrets:        secretReleases(prepared.SecretMapping),
		AuthSync:       prepared.AuthSync,
		Cleanup:        cleanup,
		RunCtx:         runCtx,
	}, nil
}

// removeStoppedSession removes a stopped session container before restarting a
// session with the same name. Finalize is skipped: the stop that preceded it
// already reconciled auth, and the persistent config store keeps any state the
// container wrote after that.
func (r *Runtime) removeStoppedSession(name string) {
	if r.backend == nil {
		return
	}
	ref := backend.SessionRef{Name: name}
	if remover, ok := r.backend.(backend.UnfinalizedRemover); ok {
		_ = remover.RemoveWithoutFinalize(context.Background(), ref)
		return
	}
	_ = r.backend.Remove(context.Background(), ref)
}

// removeStaleGateway drops a gateway sidecar left behind when an earlier start
// of this session name was interrupted before its container existed. It must
// run before the OAuth port check, which would otherwise fail on the ports the
// sidecar still publishes.
func (r *Runtime) removeStaleGateway(containerName string) {
	remover, ok := r.backend.(backend.StaleGatewayRemover)
	if !ok {
		return
	}
	if err := remover.RemoveStaleGateway(context.Background(), containerName, r.project.Hash); err != nil {
		logx.Warnf("Failed to check for a stale gateway of %s: %v", containerName, err)
	}
}

// stopExitedSessionGateways must run before the OAuth port check for the same
// reason as removeStaleGateway.
func (r *Runtime) stopExitedSessionGateways() {
	stopper, ok := r.backend.(backend.ExitedSessionGatewayStopper)
	if !ok {
		return
	}
	if err := stopper.StopExitedSessionGateways(context.Background()); err != nil {
		logx.Debugf("Gateway cleanup of exited sessions had errors: %v", err)
	}
}

func (r *Runtime) logContainerStart(containerName string, baseContainerName string) {
	if containerName != baseContainerName && !r.run.Background && r.run.SessionName == "" {
		logx.Warnf("Container name %s is already in use; starting new session as %s", baseContainerName, containerName)
	}
	if r.run.Background {
		logx.Successf("Starting background session %q for: %s", r.friendlySessionName(), r.project.Name)
		return
	}
	if r.run.Admin {
		logx.Successf("Starting container for: %s (admin shell)", r.project.Name)
		return
	}
	logx.Successf("Starting container for: %s", r.project.Name)
}

func (r *Runtime) prepareMounts() (*mountAccumulator, hostGitIdentity, error) {
	baseMounts, baseEnv := r.baseMounts()
	mountArgs := newMountAccumulator(baseMounts, baseEnv)
	r.addDevcontainerMounts(mountArgs)
	r.addAdditionalMounts(mountArgs)
	r.addUserCommandMount(mountArgs)
	r.addWorktreeMetadataMounts(mountArgs)
	gitIdentity, err := r.addGitConfigMount(mountArgs)
	if err != nil {
		return nil, hostGitIdentity{}, err
	}
	r.addSSHMount(mountArgs)
	if err := r.addImageInboxMount(mountArgs); err != nil {
		return nil, hostGitIdentity{}, err
	}
	if err := r.addCacheMounts(mountArgs); err != nil {
		return nil, hostGitIdentity{}, err
	}
	r.addHistoryMounts(mountArgs)
	r.addMemoryMounts(mountArgs)
	r.addToolConfigMounts(mountArgs)
	if err := r.prepareToolConfigSource(); err != nil {
		return nil, hostGitIdentity{}, err
	}
	if !r.toolConfigSourceHandlesSkills() {
		if err := r.addSkillMounts(mountArgs); err != nil {
			return nil, hostGitIdentity{}, err
		}
	}
	r.addIdeBridgeMount(mountArgs)
	r.addDevcontainerEnv(mountArgs)
	if err := r.protectGitConfigFiles(mountArgs); err != nil {
		return nil, hostGitIdentity{}, err
	}
	return mountArgs, gitIdentity, nil
}

func (r *Runtime) prepareVolumes(containerName string, baseContainerName string, mountArgs *mountAccumulator) (preparedVolumes, error) {
	if r.backend == nil {
		return preparedVolumes{}, fmt.Errorf("runtime backend is not configured")
	}
	volumeSuffix := r.currentConfigVolumeSuffix(containerName, baseContainerName)
	vm := newVolumeManager(r)
	prep, stores := vm.BuildPrep(volumeSuffix)
	cleanup := r.ephemeralVolumeCleanup(stores)
	state, err := r.backend.PrepareStores(context.Background(), prep)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return preparedVolumes{}, err
	}
	stores.PersistedEnvAvailable = state.PersistedEnvAvailable

	r.addConfigMount(mountArgs, stores.Config)
	r.addAuthMount(mountArgs, stores.Auth)
	r.addSharedAuthDirMounts(mountArgs)
	r.addFeatureAuthMounts(mountArgs, stores.Features)
	r.addEnvStore(mountArgs, stores.Env)

	authState, secretMapping, err := newAuthManager(r).Prepare(mountArgs.EnvPtr(), stores)
	if err != nil {
		if cleanup != nil {
			cleanup()
		}
		return preparedVolumes{}, err
	}

	r.logCredentials(authState)
	if err := r.addGatewayCAMount(mountArgs); err != nil {
		if cleanup != nil {
			cleanup()
		}
		return preparedVolumes{}, err
	}
	r.addDirenvMount(mountArgs)
	if r.configSourceDir == "" {
		r.addToolSettingsTemplate(mountArgs)
	}

	return preparedVolumes{
		Stores:        stores,
		AuthState:     authState,
		SecretMapping: secretMapping,
		AuthSync:      vm.authSyncSpec(stores),
		Cleanup:       cleanup,
	}, nil
}

// foregroundContainerName picks the container for an unnamed foreground
// session: the base name, unless that container exists or a running session
// (such as a detached IDE session) holds the default store. A numbered name
// lets deriveConfigVolumeSuffix give the session its own store.
func (r *Runtime) foregroundContainerName(baseContainerName string) string {
	if r.containerExists(baseContainerName) || r.runningConfigKeyExists(defaultConfigKey) {
		return r.containerName()
	}
	return baseContainerName
}

func (r *Runtime) setConfigVolumeSuffix(containerName string, baseContainerName string) {
	r.configVolSuffix = r.deriveConfigVolumeSuffix(containerName, baseContainerName)
	r.configVolReady = true
}

func (r *Runtime) currentConfigVolumeSuffix(containerName string, baseContainerName string) string {
	if r.configVolReady {
		return r.configVolSuffix
	}
	return r.deriveConfigVolumeSuffix(containerName, baseContainerName)
}

func (r *Runtime) deriveConfigVolumeSuffix(containerName string, baseContainerName string) string {
	if r.run.Ephemeral {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	// IDE tools run detached only because the IDE runs on the host, so an
	// unnamed IDE session picks its store like a foreground run: the default
	// store, unless a running session already holds it.
	if r.run.Background && r.run.SessionName == "" && r.profile.OpensIDE() {
		if r.runningConfigKeyExists(defaultConfigKey) {
			logx.Warnf("Another running %s session uses the default config store, so this session gets its own and its chats won't carry over. Stop the other session (`%s ps`, `%s stop <name>`) to keep using the default store.", r.profile.Name, model.AppName, model.AppName)
			return r.resolvedSessionName()
		}
		return ""
	}
	// Named sessions (background or explicit --name) get a stable
	// store suffix derived from the session name so stores persist across
	// stop/start cycles.
	if r.run.Background || r.run.SessionName != "" {
		return r.resolvedSessionName()
	}
	suffix, ok := strings.CutPrefix(containerName, baseContainerName+"-")
	if !ok || !r.runningConfigKeyExists(defaultConfigKey) {
		return ""
	}
	return suffix
}

// sessionGeneratedKey is the per-session subdirectory name that isolates
// host-side generated content (the config source and the skills mount) between
// concurrent sessions of the same project and tool. It mirrors the config-store
// suffix, so sessions that differ only in their selection (for example enabled
// features, which change the composed skills) never share a generated directory
// and cannot clobber each other's read-only mounts.
func (r *Runtime) sessionGeneratedKey() string {
	if r.configVolReady && strings.TrimSpace(r.configVolSuffix) != "" {
		return strings.TrimSpace(r.configVolSuffix)
	}
	return defaultConfigKey
}

// runningConfigKeyExists reports whether a running session for this tool and
// project already uses the given config-store key. How that is
// tracked (a Docker label today) is a backend detail behind
// ConfigStoreConflictChecker.
func (r *Runtime) runningConfigKeyExists(key string) bool {
	if strings.TrimSpace(key) == "" || r.backend == nil {
		return false
	}
	checker, ok := r.backend.(backend.ConfigStoreConflictChecker)
	if !ok {
		return false
	}
	inUse, err := checker.ConfigStoreKeyInUse(context.Background(), backend.SessionMeta{
		Tool:        r.profile.Name,
		ProjectHash: r.project.Hash,
	}, key)
	if err != nil {
		return false
	}
	return inUse
}

func (r *Runtime) prepareRunContext(authState model.AuthState) model.RunContext {
	return model.RunContext{
		Host:       r.host,
		Project:    r.project,
		Profile:    r.profile,
		Run:        r.run,
		Auth:       r.auth,
		AuthState:  authState,
		Build:      r.build,
		RunSources: r.runSources,
	}
}

func (r *Runtime) ephemeralVolumeCleanup(stores storeSet) func() {
	if !r.run.Ephemeral || stores.Config == nil {
		return nil
	}
	configStore := *stores.Config
	return func() {
		// Retry loop: AutoRemove containers are torn down asynchronously
		// after WaitConditionNotRunning returns, so the volume may still
		// be in use briefly.
		const maxAttempts = 5
		for i := range maxAttempts {
			err := r.removeConfigStore(configStore)
			if err == nil {
				return
			}
			if i < maxAttempts-1 {
				time.Sleep(200 * time.Millisecond)
			} else {
				logx.Warnf("Failed to remove ephemeral config store: %v", err)
			}
		}
	}
}

func (r *Runtime) removeConfigStore(configStore backend.StoreRef) error {
	if r.backend == nil || r.backend.Storage() == nil {
		return fmt.Errorf("backend storage unavailable")
	}
	return r.backend.Storage().Remove(context.Background(), configStore.Key, configStore.Kind)
}

func mergeCleanup(primary func(), secondary func()) func() {
	if primary == nil {
		return secondary
	}
	if secondary == nil {
		return primary
	}
	return func() {
		primary()
		secondary()
	}
}

func backendEnv(env []string) []backend.EnvVar {
	out := make([]backend.EnvVar, 0, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			continue
		}
		out = append(out, backend.EnvVar{Name: key, Value: value})
	}
	return out
}

func secretReleases(mapping SecretMapping) []backend.SecretRelease {
	if len(mapping.Entries) == 0 {
		return nil
	}
	secrets := make([]backend.SecretRelease, 0, len(mapping.Entries))
	for _, entry := range mapping.Entries {
		secrets = append(secrets, backend.SecretRelease{
			SecretID:    entry.SecretID,
			Placeholder: entry.Placeholder,
			Value:       entry.Value,
			HTTP: &backend.HTTPReleaseRule{
				Hosts:      append([]string(nil), entry.Hosts...),
				Header:     entry.Header,
				Format:     entry.Format,
				ExactHosts: entry.ExactHosts,
			},
		})
	}
	return secrets
}

// addUniquePort maps a port that the devcontainer, the tool or a feature
// declares, unless the run maps it already. A hinted port that is in use
// stays unmapped: mapping it here would fail the start that applyPortHints
// just kept alive.
func (r *Runtime) addUniquePort(port string, message string, args ...any) {
	hasHost, hasContainer, hasExact := util.PortMappingState(r.run.Ports, port)
	if hasExact || hasHost || hasContainer {
		return
	}
	if slices.Contains(r.skippedPortHints, port) {
		return
	}
	r.run.Ports = append(r.run.Ports, port)
	logx.Infof(message, args...)
}

// applyPortHints maps the ports the tool hints at, which are OAuth callback
// ports. A hint is best effort: only one session at a time can publish a host
// port, so a session starts without the mapping while the port is in use.
func (r *Runtime) applyPortHints(runCtx *model.RunContext) {
	// Every session takes the locks of several hinted ports in the same
	// order, so two sessions cannot wait for each other.
	hints := slices.Clone(r.handler.PortHints(*runCtx))
	slices.Sort(hints)
	for _, port := range slices.Compact(hints) {
		if hasHost, hasContainer, _ := util.PortMappingState(r.run.Ports, port); hasHost || hasContainer {
			continue
		}
		release := r.acquirePortHintLock(port)
		holder, err := util.HostPortHolder(util.DefaultPortHostIP, port)
		if err != nil {
			logx.Debugf("Failed to probe host port %s: %v", port, err)
		}
		if holder != "" {
			release()
			r.logSkippedPortHint(port, holder, runCtx.AuthState)
			r.skippedPortHints = append(r.skippedPortHints, port)
			continue
		}
		r.releasePortHintLocks = append(r.releasePortHintLocks, release)
		r.run.Ports = append(r.run.Ports, port)
		logx.Infof("Auto-mapped port %s for %s", port, util.TitleCase(r.profile.Name))
	}
	runCtx.Run = r.run
	runCtx.SkippedPortHints = r.skippedPortHints
}

// acquirePortHintLock takes the lock that a session holds from finding a
// hinted or callback port free until its container runs and publishes the
// port. Sessions that start at the same time would otherwise all find the port
// free, and all but one would fail in the container engine. The lock is per
// port and shared by all projects and tools. It is an optimization of a
// best-effort mapping, so a failure to take it does not stop the start.
func (r *Runtime) acquirePortHintLock(port string) func() {
	release, err := util.AcquireFileLock(config.HostPortHintLockPath(r.host.Home, port), logWaitingForSessionStart)
	if err != nil {
		logx.Debugf("Failed to acquire the port hint lock for %s: %v", port, err)
		return func() {}
	}
	return release
}

// logSkippedPortHint warns only when the tool has no credential at all, which
// is when the user most likely wants the login that the port is for.
func (r *Runtime) logSkippedPortHint(port string, holder string, state model.AuthState) {
	logf := logx.Infof
	if !state.HasAnySession() && !state.HasAnyEnvCredential() {
		logf = logx.Warnf
	}
	logf("Port %s is in use on %s and was not mapped for %s; a browser login that calls back to it cannot complete in this session (`enclave ps` lists sessions that publish ports)", port, holder, util.TitleCase(r.profile.Name))
}

func (r *Runtime) applyDevcontainerPorts() {
	if r.devcontainer == nil || len(r.devcontainer.ForwardPorts) == 0 {
		return
	}
	for _, port := range r.devcontainer.ForwardPorts {
		r.addUniquePort(port, "Devcontainer port forwarding: %s", port)
	}
}

// applyProfilePorts publishes the ports declared by the tool extension.
// Each entry is injected into the run's port list, so it flows through the
// same resolution (loopback-by-default) and isolation seam (gateway vs tool
// container) as a user-supplied -p. Ports the user already mapped explicitly
// are skipped.
func (r *Runtime) applyProfilePorts() {
	for _, p := range r.profile.Ports {
		if !p.Publish {
			continue
		}
		r.addDeclaredPort(p)
	}
}

// announcePublishedPorts reports port information once the session is
// started: one forwarding line per published port — with auto-assigned host
// ports resolved from the live bindings — and the resolved URL for each
// declared, published port. Announcing only after start keeps the lines
// truthful: a failed bind never prints a forwarding that did not happen.
func (r *Runtime) announcePublishedPorts(containerName string) {
	var bindings []backend.PortMapping
	if hasAutoAssignedPort(r.run.Ports) {
		bindings = r.sessionPortBindings(containerName)
	}
	r.logPortForwardings(bindings)
	r.logDeclaredPortAvailability(bindings)
}

func hasAutoAssignedPort(ports []string) bool {
	for _, spec := range ports {
		if hostPort, _, ok := util.SplitPortMapping(spec); ok && hostPort == "0" {
			return true
		}
	}
	return false
}

// logPortForwardings prints one forwarding line per published port. The
// loopback default mirrors ResolvePorts, so the printed host-IP matches the
// actual binding. Auto-assigned host ports show the daemon-picked value from
// the live bindings, or "<auto>" when the binding cannot be read back.
func (r *Runtime) logPortForwardings(bindings []backend.PortMapping) {
	for _, spec := range r.run.Ports {
		hostIP, hostPort, containerPort, ok := util.ParsePortSpec(spec)
		if !ok {
			continue
		}
		if hostIP == "" {
			hostIP = util.DefaultPortHostIP
		}
		if hostPort == "0" {
			if binding := boundPortMapping(bindings, containerPort); binding != nil {
				hostIP, hostPort = binding.HostIP, binding.HostPort
			} else {
				hostPort = "<auto>"
			}
		}
		logx.Infof("Port forwarding: %s:%s -> %s", hostIP, hostPort, containerPort)
	}
}

// applyFeaturePorts publishes the ports declared by enabled feature mixins.
// It runs after applyProfilePorts, so user -p mappings and tool-declared
// ports win the dedup over feature declarations.
func (r *Runtime) applyFeaturePorts() {
	for _, feature := range r.features {
		for _, p := range feature.Ports {
			if !p.Publish {
				continue
			}
			r.addDeclaredPort(p)
		}
	}
}

// addDeclaredPort injects a declared PortConfig into the run's port list
// unless its container port is already mapped. "auto" entries use the "0"
// host-port sentinel so the daemon assigns a free host port; they dedup on
// the container port only, since their host port cannot conflict.
func (r *Runtime) addDeclaredPort(p model.PortConfig) {
	port := strconv.Itoa(p.Container)
	if p.HostAllocation != model.HostAllocationAuto {
		r.addUniquePort(port, "Publishing declared port %s for %s", port, p.Label)
		return
	}
	_, hasContainer, _ := util.PortMappingState(r.run.Ports, port)
	if hasContainer {
		return
	}
	spec := "0:" + port
	r.run.Ports = append(r.run.Ports, spec)
	logx.Infof("Publishing declared port %s for %s (auto-assigned host port)", port, p.Label)
}

// declaredPortConfigs returns the tool's declared ports followed by those of
// the enabled features.
func (r *Runtime) declaredPortConfigs() []model.PortConfig {
	ports := append([]model.PortConfig(nil), r.profile.Ports...)
	for _, feature := range r.features {
		ports = append(ports, feature.Ports...)
	}
	return ports
}

// logDeclaredPortAvailability tells the user where each declared, published
// port with an openUrl is reachable. The {host_port} placeholder resolves
// from the mapped host binding; auto-assigned host ports use the live
// bindings of the started session, falling back to a hint at enclave ps when
// the binding cannot be read back.
func (r *Runtime) logDeclaredPortAvailability(bindings []backend.PortMapping) {
	for _, p := range r.declaredPortConfigs() {
		if !p.Publish || p.OpenURL == "" {
			continue
		}
		containerPort := strconv.Itoa(p.Container)
		hostPort, ok := hostPortForContainerPort(r.run.Ports, containerPort)
		if !ok {
			continue
		}
		if hostPort == "0" {
			hostPort = boundHostPort(bindings, containerPort)
			if hostPort == "" {
				logx.Infof("%s port %s has an auto-assigned host port; run '%s ps' to see it", p.Label, containerPort, model.AppName)
				continue
			}
		}
		url := strings.ReplaceAll(p.OpenURL, model.PortHostPlaceholder, hostPort)
		logx.Successf("%s available at %s", p.Label, url)
	}
}

// sessionPortBindings reads the live port bindings of a started session so
// auto-assigned host ports can be reported with their real value.
func (r *Runtime) sessionPortBindings(containerName string) []backend.PortMapping {
	if r.backend == nil {
		return nil
	}
	session, err := r.backend.Inspect(context.Background(), backend.SessionRef{Name: containerName})
	if err != nil || session == nil {
		return nil
	}
	return session.Ports
}

func boundPortMapping(bindings []backend.PortMapping, containerPort string) *backend.PortMapping {
	for i := range bindings {
		b := &bindings[i]
		if b.ContainerPort == containerPort && b.HostPort != "" && b.HostPort != "0" {
			return b
		}
	}
	return nil
}

func boundHostPort(bindings []backend.PortMapping, containerPort string) string {
	if b := boundPortMapping(bindings, containerPort); b != nil {
		return b.HostPort
	}
	return ""
}

func (r *Runtime) runContainer(runCtx context.Context, ctx *ExecutionContext, releaseStartLock func()) error {
	be := r.backend
	if be == nil {
		return fmt.Errorf("runtime backend is not configured")
	}
	// runCtx turns the interrupt signals into a cancelled start that returns
	// through the deferred restore; termtint must not re-raise them and kill the
	// process while the gateway is still being removed.
	restoreTint := termtint.Begin(r.run.SessionTint, termtint.CallerHandles(interruptSignals...))
	defer restoreTint()
	// The session-start lock must be released via OnStarted, not after Run
	// returns: Run blocks for the whole foreground session, and holding the
	// lock that long would stall every other session start for this tool and
	// project. The deferred release in Execute only backstops error paths.
	_, err := be.Run(runCtx, r.backendRequest(ctx, false, true), backend.AttachIO{TTY: AttachTTY(), HostEnv: r.agentHostEnv(), OnStarted: func() {
		releaseStartLock()
		r.announcePublishedPorts(ctx.ContainerName)
	}})
	return err
}

// agentHostEnv returns host_env for a session that runs the agent. A shell
// gets none, since host_env typically labels the terminal as running an agent.
func (r *Runtime) agentHostEnv() map[string]string {
	if r.run.Shell {
		return nil
	}
	return r.run.HostEnv
}

func (r *Runtime) backendRequest(ctx *ExecutionContext, detached bool, interactive bool) backend.Request {
	env := r.containerEnv(ctx, interactive)
	user := ""
	r.applyDevcontainerUserIntent(&user, &env)
	r.applyRuntimeUIDRemapIntent(&user, &env)

	req := backend.Request{
		Session: backend.SessionMeta{
			Tool:         r.profile.Name,
			ProjectHash:  r.project.Hash,
			Worktree:     r.project.Dir,
			RealWorktree: r.project.RealDir,
			Name:         ctx.ContainerName,
			DisplayName:  r.sessionDisplayName(ctx.ContainerName, detached),
			Background:   detached,
			Yolo:         r.yoloEnabled,
			ImageInbox:   r.run.ImageInbox,
			Provenance:   r.provenance,
		},
		Image:           r.build.ImageName,
		Argv:            newCommandBuilder(r).Build(),
		Env:             backendEnv(env),
		WorkingDir:      r.projectDir,
		User:            user,
		Mounts:          append([]backend.Mount(nil), ctx.Mounts...),
		ProtectedFiles:  append([]string(nil), ctx.ProtectedFiles...),
		MustNotCreate:   ctx.MustNotCreate,
		Stores:          append([]backend.PersistentStore(nil), ctx.Stores...),
		Network:         ctx.Network,
		Ports:           append([]backend.PortMapping(nil), ctx.Ports...),
		Security:        backend.SecurityPosture{Admin: r.run.Admin},
		Secrets:         append([]backend.SecretRelease(nil), ctx.Secrets...),
		RuntimeUIDRemap: r.build.RuntimeUIDRemap,
		Detached:        detached,
	}
	if !detached {
		// Post-run sync only applies to foreground sessions; detached sessions
		// reconcile via Stop/Remove finalize while the container still exists.
		req.AuthSync = ctx.AuthSync
	}
	// A restricted session's hostname is the gateway's own. An unrestricted
	// session keeps its hostname; when it joins a gateway's network namespace,
	// the backend sets it on the gateway.
	if req.Network.Mode == backend.NetworkModeUnrestricted {
		req.Hostname = model.HostnamePrefix + r.project.Name
	}
	return req
}

func (r *Runtime) containerEnv(ctx *ExecutionContext, interactive bool) []string {
	env := append([]string{}, ctx.Env...)
	if !envHasKey(env, "TZ") {
		if tz := r.containerTimeZone(); tz != "" {
			env = append(env, "TZ="+tz)
		}
	}
	if !interactive {
		return env
	}
	if hostTERM := os.Getenv("TERM"); hostTERM != "" && !r.envVarSet("TERM") {
		env = append(env, "TERM="+hostTERM)
	}
	if val := os.Getenv("COLORTERM"); val != "" && !r.envVarSet("COLORTERM") {
		env = append(env, "COLORTERM="+val)
	}
	return env
}

// sessionDisplayName returns the session name recorded in the session label:
// the value the user supplied, so that consumers of the label keep seeing what
// was typed. Lookups sanitize both sides instead of relying on the stored form.
func (r *Runtime) sessionDisplayName(containerName string, background bool) string {
	if background || r.run.SessionName != "" || containerName != r.baseContainerName() {
		return r.friendlySessionName()
	}
	return ""
}

func (r *Runtime) baseContainerName() string {
	return fmt.Sprintf("%s-%s-%s", model.AppName, r.profile.Name, r.project.Hash)
}

func (r *Runtime) containerName() string {
	return r.baseContainerName() + "-" + r.resolvedSessionName()
}

// friendlySessionName returns the user-facing session name: the original
// user-supplied value when set, otherwise the auto-generated name.
func (r *Runtime) friendlySessionName() string {
	if r.run.SessionName != "" {
		return r.run.SessionName
	}
	return r.resolvedSessionName()
}

// resolvedSessionName returns the session name to use, computing and caching it
// on first call so that all callers within a single execution see the same value.
func (r *Runtime) resolvedSessionName() string {
	if r.sessionName != "" {
		return r.sessionName
	}
	if r.run.SessionName != "" {
		r.sessionName = model.SanitizeSessionName(r.run.SessionName)
	} else {
		r.sessionName = r.nextSessionName()
	}
	return r.sessionName
}

func hostPortForContainerPort(ports []string, target string) (string, bool) {
	for _, port := range ports {
		hostPort, containerPort, ok := util.SplitPortMapping(port)
		if !ok {
			continue
		}
		if containerPort == target {
			return hostPort, true
		}
	}
	return "", false
}

func (r *Runtime) containerExists(name string) bool {
	if r.backend == nil {
		return false
	}
	sessions, err := r.backend.List(context.Background(), backend.SessionFilter{All: true, ExactName: name})
	if err != nil {
		return false
	}
	return len(sessions) > 0
}

func (r *Runtime) containerIsRunning(name string) bool {
	if r.backend == nil {
		return false
	}
	sessions, err := r.backend.List(context.Background(), backend.SessionFilter{RunningOnly: true, ExactName: name})
	if err != nil {
		return false
	}
	return len(sessions) > 0
}

// withStoreLock serializes cross-process access to a persistent store while fn
// runs. A nil store or a backend without locking support runs fn directly.
func (r *Runtime) withStoreLock(store *backend.StoreRef, fn func() error) error {
	if store == nil || r.backend == nil {
		return fn()
	}
	if locker, ok := r.backend.Storage().(backend.StoreLocker); ok {
		return locker.WithStoreLock(context.Background(), store.Key, store.Kind, fn)
	}
	return fn()
}

func (r *Runtime) baseMounts() ([]backend.Mount, []string) {
	var mounts []backend.Mount
	readOnly := model.ProjectMountIsReadonly(r.run.ProjectMount)
	// Skip the default project mount when the devcontainer defines an explicit
	// workspaceMount — the devcontainer mount handles the project directory and
	// adding both would cause a "Duplicate mount point" error from Docker.
	if r.devcontainer == nil || strings.TrimSpace(r.devcontainer.WorkspaceMount) == "" {
		mounts = append(mounts, bindMount(r.project.Dir, r.project.Dir, readOnly))
		if r.projectDir != r.project.Dir && r.devcontainer != nil {
			mounts = append(mounts, bindMount(r.project.Dir, r.projectDir, readOnly))
		}
	}
	env := []string{
		"PROJECT_DIR=" + r.projectDir,
		"TOOL=" + r.profile.Name,
		model.EnvProjectMount + "=" + model.ProjectMountMode(r.run.ProjectMount),
	}
	env = append(env, r.specEnvVariables()...)
	return mounts, env
}

// validEnvKeyPattern matches POSIX-shell-safe environment variable names.
var validEnvKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// specEnvVariables renders the session's spec environment.variables into
// "KEY=VALUE" entries, in sorted key order for deterministic output. Enabled
// mixins contribute first (in feature order); the tool spec wins on key
// conflicts. Invalid keys and keys that would shadow reserved/prefixed env
// vars are skipped with a warning rather than overriding them.
func (r *Runtime) specEnvVariables() []string {
	merged := map[string]string{}
	for _, feature := range r.features {
		for k, v := range feature.EnvVariables {
			merged[k] = v
		}
	}
	for k, v := range r.profile.EnvVariables {
		merged[k] = v
	}
	if len(merged) == 0 {
		return nil
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	env := make([]string, 0, len(keys))
	for _, key := range keys {
		if !validEnvKeyPattern.MatchString(key) {
			logx.Warnf("Ignoring invalid environment.variables key %q (must match %s)", key, validEnvKeyPattern.String())
			continue
		}
		if model.IsReservedEnvKey(key) {
			warnReservedEnvKeys("environment.variables", []string{key})
			continue
		}
		env = append(env, key+"="+merged[key])
	}
	return env
}

// specProxyManaged unions environment.proxyManaged across the tool spec and
// all enabled mixins, so a mixin-declared credential keeps its placeholder
// selection without relying on the tool spec.
func (r *Runtime) specProxyManaged() []string {
	out := append([]string(nil), r.profile.ProxyManaged...)
	for _, feature := range r.features {
		out = append(out, feature.ProxyManaged...)
	}
	return out
}

func (r *Runtime) sessionNetworkInputs() policy.SessionNetworkInputs {
	inputs := policy.NewSessionNetworkInputs(r.profile, r.features, r.run)
	inputs.ReleaseHostOverrides = r.releaseHostOverrides
	return inputs
}

// setReleaseHostOverrides records the release hosts selected at runtime. The
// effective policy unions release hosts into the allow set and is memoized, so
// a policy resolved before this point would miss the selected host; drop the
// memo instead of relying on call order.
func (r *Runtime) setReleaseHostOverrides(overrides map[string][]string) {
	r.releaseHostOverrides = overrides
	if len(overrides) == 0 || !r.policyResolved {
		return
	}
	logx.Debugf("Effective network policy was resolved before the release host overrides; recomputing it.")
	r.policyResolved = false
	r.policyResult = policy.ResolveResult{}
	r.policyErr = nil
}

// addWorktreeMetadataMounts mounts the linked-worktree gitdir/commondir
// according to worktree_metadata: follow ties them to the project mount mode,
// readonly forces them read-only, none skips them entirely.
func (r *Runtime) addWorktreeMetadataMounts(mountArgs *mountAccumulator) {
	mode := model.WorktreeMetadataMode(r.run.WorktreeMetadata)
	if mode == model.WorktreeMetadataNone {
		return
	}
	validated := append([]string{}, r.validatedDirs...)
	validated = append(validated, r.validatedReadonlyDirs...)
	readOnly := mode == model.WorktreeMetadataReadonly || model.ProjectMountIsReadonly(r.run.ProjectMount)
	sensitive := mounts.NewSensitivePaths(r.host.Home, config.HostAppDataDirs(r.host.Home), config.HostEnclaveRoots(r.host.Home))
	mounts.AddWorktree(mountArgs.MountsPtr(), r.project, &validated, readOnly, sensitive)
}

func (r *Runtime) addAdditionalMounts(mountArgs *mountAccumulator) {
	if !model.ProjectMountIsReadonly(r.run.ProjectMount) {
		mounts.AddAdditional(mountArgs.MountsPtr(), r.validatedDirs, false)
		mounts.AddAdditional(mountArgs.MountsPtr(), r.validatedReadonlyDirs, true)
		return
	}

	var writableDirs []string
	readOnlyDirs := append([]string{}, r.validatedReadonlyDirs...)
	projectRoot := strings.TrimSpace(r.project.RealDir)
	if projectRoot == "" {
		projectRoot = strings.TrimSpace(r.project.Dir)
	}
	for _, dir := range r.validatedDirs {
		if projectRoot != "" && util.PathWithin(projectRoot, dir) {
			logx.Warnf("Additional directory %s is inside the project tree and was mounted read-only because project_mount=readonly", dir)
			readOnlyDirs = append(readOnlyDirs, dir)
			continue
		}
		writableDirs = append(writableDirs, dir)
	}
	mounts.AddAdditional(mountArgs.MountsPtr(), writableDirs, false)
	mounts.AddAdditional(mountArgs.MountsPtr(), readOnlyDirs, true)
}

func (r *Runtime) addGitConfigMount(mounts *mountAccumulator) (hostGitIdentity, error) {
	gitconfig := filepath.Join(r.host.Home, ".gitconfig")
	if util.PathExists(gitconfig) {
		mounts.AddMount(bindMount(gitconfig, "/tmp/host_gitconfig", true))
	}
	identity, err := resolveHostGitIdentity(r.host.Home, r.project.Dir)
	if err != nil {
		return hostGitIdentity{}, err
	}
	addHostGitIdentityEnv(mounts, identity)
	return identity, nil
}

func (r *Runtime) addSSHMount(mounts *mountAccumulator) {
	sshDir := config.HostSSHDir(r.host.Home)
	if util.PathExists(sshDir) {
		mounts.AddMount(bindMount(sshDir, r.containerHome+"/"+model.ContainerSSHDir, true))
		logx.Infof("SSH directory mounted read-only")
		return
	}
	logx.Warnf("SSH not configured. Run '%s ssh-init' to enable SSH operations.", model.AppName)
}

// addImageInboxMount mounts the project's image inbox on the session's
// container engine read-only. The container can only read host images the
// user imported on the host; it has no way to add any itself.
func (r *Runtime) addImageInboxMount(mounts *mountAccumulator) error {
	if !r.run.ImageInbox {
		return nil
	}
	if r.backend == nil {
		return fmt.Errorf("image inbox: no container backend selected")
	}
	// Held until the session start lock is released, once the container
	// exists: a sweep in between would see no session holding the inbox.
	// Shared, because only sweeps need to wait for a start, not other starts.
	release, err := util.AcquireSharedFileLock(config.HostImageInboxLockPath(r.host.Home), func() {
		logx.Infof("Waiting for another enclave command to finish removing image inboxes.")
	})
	if err != nil {
		return fmt.Errorf("acquire image inbox lock: %w", err)
	}
	r.releaseImageInboxLock = release
	inboxDir, err := config.EnsureHostImageInboxDir(r.host.Home, r.backend.Name(), r.project.Hash)
	if err != nil {
		return fmt.Errorf("create image inbox: %w", err)
	}
	mounts.AddMount(disposableDirMount(inboxDir, model.ContainerImageInboxDir, true))
	mounts.AddEnv(model.EnvImageInbox, model.ContainerImageInboxDir)
	logx.Infof("Image inbox mounted read-only at %s", model.ContainerImageInboxDir)
	return nil
}

// addUserCommandMount exposes the host session command tree read-only inside
// the container at a fixed neutral path. It intentionally does not mirror the
// host home layout (unlike mounts.AddAdditional) and never references the host/
// command tree, keeping host commands invisible in-container.
func (r *Runtime) addUserCommandMount(mounts *mountAccumulator) {
	if r.userCommandMount == nil {
		return
	}
	mounts.AddMount(bindMount(r.userCommandMount.HostDir, r.userCommandMount.ContainerPath, true))
	logx.Infof("User session commands mounted read-only at %s", r.userCommandMount.ContainerPath)
}

func (r *Runtime) addHistoryMounts(mounts *mountAccumulator) {
	if r.run.NoHistory {
		return
	}
	projectDataDir := config.HostProjectHistoryDir(r.host.Home, r.project.Hash, r.profile.Name)
	_ = os.MkdirAll(projectDataDir, 0o700)
	historyDir := r.containerHome + "/" + model.ContainerHistoryDir
	mounts.AddMount(bindMount(projectDataDir, historyDir, false))
	mounts.AddEnv("HISTFILE", historyDir+"/bash_history")
}

func (r *Runtime) addMemoryMounts(mounts *mountAccumulator) {
	if r.run.MemoryDisabled() {
		return
	}
	if r.profile.MemoryDir == "" {
		return
	}
	memDir := config.HostProjectMemoryDir(r.host.Home, r.project.Hash, r.profile.Name)
	if r.profile.MemoryScope == model.MemoryScopeSession {
		memDir = config.HostProjectMemorySessionDir(r.host.Home, r.project.Hash, r.profile.Name, r.sessionGeneratedKey())
	}
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		logx.Warnf("Failed to create memory directory %s: %v", memDir, err)
		return
	}
	containerMemDir := resolveContainerProfilePath(r.containerHome, r.profile.MemoryDir)
	mounts.AddMount(bindMount(memDir, containerMemDir, false))
}

// ensureHostPlaceholderFile touches hostPath if it does not yet exist, so that
// Docker bind-mounts a file rather than creating a directory in its place.
func ensureHostPlaceholderFile(hostPath string) {
	if _, err := os.Stat(hostPath); os.IsNotExist(err) {
		// #nosec G304 -- hostPath is built from a trusted directory plus a trusted basename.
		if f, err := os.Create(hostPath); err == nil {
			if err := f.Close(); err != nil {
				logx.Debugf("Failed to close %s: %v", hostPath, err)
			}
		}
	}
}

func (r *Runtime) addToolConfigMounts(mounts *mountAccumulator) {
	if r.run.NoHistory {
		return
	}
	// Config files created in container that should persist across sessions.
	// Each file is touched (if not exists) to ensure Docker mounts a file, not a directory.
	configDir := config.HostProjectHomeConfigDir(r.host.Home, r.project.Hash, r.profile.Name)
	_ = os.MkdirAll(configDir, 0o700)

	for _, name := range model.ContainerHomeConfigFiles {
		hostPath := filepath.Join(configDir, strings.TrimPrefix(name, "."))
		ensureHostPlaceholderFile(hostPath)
		mounts.AddMount(bindMount(hostPath, r.containerHome+"/"+name, false))
	}
}

func (r *Runtime) addDevcontainerMounts(mountArgs *mountAccumulator) {
	if r.devcontainer == nil {
		return
	}
	if r.devcontainer.WorkspaceMount != "" {
		if parsed, err := devcontainer.ParseMountSpec(r.devcontainer.WorkspaceMount, r.project.Dir, r.host.Home); err != nil {
			logx.Warnf("Invalid devcontainer workspaceMount: %v", err)
		} else if devcontainer.IsBlockedMount(parsed, r.project.Dir) {
			logx.Warnf("devcontainer workspaceMount source %q is blocked for security; ignoring (only paths inside the project directory may be bind-mounted via devcontainer config)", parsed.Source)
		} else {
			mounts.ApplyProjectMountMode(&parsed, r.run.ProjectMount)
			mountArgs.AddMount(parsed)
		}
	}
	for _, mount := range r.devcontainer.Mounts {
		if strings.TrimSpace(mount) == "" {
			continue
		}
		parsed, err := devcontainer.ParseMountSpec(mount, r.project.Dir, r.host.Home)
		if err != nil {
			logx.Warnf("Invalid devcontainer mount: %v", err)
			continue
		}
		if devcontainer.IsBlockedMount(parsed, r.project.Dir) {
			logx.Warnf("devcontainer mount source %q is blocked for security; ignoring (only paths inside the project directory may be bind-mounted via devcontainer config)", parsed.Source)
			continue
		}
		mounts.ApplyProjectMountMode(&parsed, r.run.ProjectMount)
		mountArgs.AddMount(parsed)
	}
}

func (r *Runtime) addDevcontainerEnv(mounts *mountAccumulator) {
	if r.devcontainer == nil {
		return
	}
	mounts.AddEnv(model.EnvDevcontainer, "1")
	if remoteUser := r.devcontainerRemoteUser(); remoteUser != "" && r.shouldApplyDevcontainerRemoteUser(remoteUser) {
		mounts.AddEnv(model.EnvDevcontainerRemoteUser, remoteUser)
	}
	if r.devcontainer.PostCreateCommand != "" {
		mounts.AddEnv(model.EnvDevcontainerPostCreate, r.devcontainer.PostCreateCommand)
	}
	if r.devcontainer.PostStartCommand != "" {
		mounts.AddEnv(model.EnvDevcontainerPostStart, r.devcontainer.PostStartCommand)
	}
	if len(r.devcontainer.ContainerEnv) > 0 {
		for key, value := range r.devcontainer.ContainerEnv {
			if key == "" {
				continue
			}
			if model.IsReservedEnvKey(key) {
				warnReservedEnvKeys("devcontainer containerEnv", []string{key})
				continue
			}
			if model.IsProxyOrTLSTrustEnvKey(key) {
				logx.Warnf("Ignoring devcontainer containerEnv key %q: proxy and TLS trust settings are not taken from devcontainer configuration", key)
				continue
			}
			mounts.AddEnv(key, value)
		}
	}
}

func (r *Runtime) applyDevcontainerUserIntent(user *string, env *[]string) {
	if r.devcontainer == nil {
		return
	}
	remoteUser := r.devcontainerRemoteUser()
	if remoteUser == "" {
		return
	}
	if r.build.UseRemoteUser {
		if r.containerUser != remoteUser {
			return
		}
		*user = remoteUser
		r.appendUserHomeEnvEntries(env, r.containerUser, r.containerHome)
		return
	}
	if r.run.Shell {
		if !r.devcontainerUserExistsCached(remoteUser) {
			logx.Warnf("devcontainer remoteUser %q not found in image; ignoring", remoteUser)
			return
		}
		*user = remoteUser
		r.appendUserHomeEnvEntries(env, remoteUser, devcontainerHome(remoteUser))
		return
	}
	if !r.remoteUserWarned {
		logx.Warnf("devcontainer remoteUser %q is ignored in agent mode; use --use-remote-user to honor remoteUser for agents or use --shell for a shell session as that user", remoteUser)
		r.remoteUserWarned = true
	}
}

func (r *Runtime) appendUserHomeEnvEntries(env *[]string, userVal, homeVal string) {
	if !r.envVarSet("USER") && !envHasKey(*env, "USER") {
		*env = append(*env, "USER="+userVal)
	}
	if !r.envVarSet("HOME") && !envHasKey(*env, "HOME") {
		*env = append(*env, "HOME="+homeVal)
	}
}

func (r *Runtime) applyRuntimeUIDRemapIntent(user *string, env *[]string) {
	if !r.build.RuntimeUIDRemap {
		return
	}
	*user = "root"
	*env = append(*env,
		model.EnvRuntimeUID+"="+r.host.UID,
		model.EnvRuntimeGID+"="+r.host.GID,
		"HOME="+r.containerHome,
		"USER="+r.containerUser,
	)
}

func (r *Runtime) envVarSet(key string) bool {
	if key == "" {
		return false
	}
	if r.devcontainer != nil {
		if _, ok := r.devcontainer.ContainerEnv[key]; ok {
			return true
		}
	}
	return false
}

func (r *Runtime) devcontainerUserExists(user string) bool {
	user = strings.TrimSpace(user)
	if user == "" {
		return false
	}
	if r.build.ImageName == "" {
		return false
	}
	return devcontainer.UserExistsInImage(r.build.ImageName, user)
}

func (r *Runtime) devcontainerUserExistsCached(user string) bool {
	user = strings.TrimSpace(user)
	if user == "" {
		return false
	}
	if r.userExistsCache == nil {
		r.userExistsCache = map[string]bool{}
	}
	if exists, ok := r.userExistsCache[user]; ok {
		return exists
	}
	exists := r.devcontainerUserExists(user)
	r.userExistsCache[user] = exists
	return exists
}

func (r *Runtime) devcontainerRemoteUser() string {
	if r.devcontainer == nil {
		return ""
	}
	return strings.TrimSpace(r.devcontainer.RemoteUser)
}

func (r *Runtime) shouldApplyDevcontainerRemoteUser(remoteUser string) bool {
	if remoteUser == "" {
		return false
	}
	if r.build.UseRemoteUser {
		return r.containerUser == remoteUser
	}
	if r.run.Shell {
		return r.devcontainerUserExistsCached(remoteUser)
	}
	return false
}

func (r *Runtime) resolveContainerUser() {
	r.containerUser = model.ContainerUser
	r.containerHome = model.ContainerHome
	if !r.build.UseRemoteUser || r.devcontainer == nil {
		return
	}
	remoteUser := r.devcontainerRemoteUser()
	if remoteUser == "" {
		logx.Warnf("devcontainer remoteUser is not set; --use-remote-user ignored")
		return
	}
	if !r.devcontainerUserExistsCached(remoteUser) {
		logx.Warnf("devcontainer remoteUser %q not found in image; ignoring", remoteUser)
		return
	}
	r.containerUser = remoteUser
	r.containerHome = devcontainerHome(remoteUser)
}

func devcontainerHome(user string) string {
	if strings.TrimSpace(user) == "" {
		return model.ContainerHome
	}
	if user == "root" {
		return "/root"
	}
	return "/home/" + user
}

func (r *Runtime) addConfigMount(mounts *mountAccumulator, configStore *backend.StoreRef) {
	if r.profile.ConfigDir == "" || configStore == nil {
		return
	}
	containerConfigDir := resolveContainerProfilePath(r.containerHome, r.profile.ConfigDir)
	mounts.AddStore(backend.PersistentStore{Kind: configStore.Kind, Key: configStore.Key, ContainerPath: containerConfigDir, CacheMmap: r.profile.QEMUStoreCacheMmap})
	configEnvVar := strings.ToUpper(r.profile.Name) + "_CONFIG_DIR"
	mounts.AddEnv(configEnvVar, containerConfigDir)
	mounts.AddEnv(model.EnvToolConfigDir, containerConfigDir)
	if settingsTarget := strings.TrimSpace(r.profile.SettingsTarget); settingsTarget != "" {
		mounts.AddEnv(model.EnvToolSettingsTarget, resolveContainerProfilePath(r.containerHome, settingsTarget))
	}
	if skillsDir := strings.TrimSpace(r.profile.SkillsDir); skillsDir != "" {
		mounts.AddEnv(model.EnvToolSkillsDir, resolveContainerProfilePath(r.containerHome, skillsDir))
	}
	if r.yoloEnabled {
		mounts.AddEnv(model.EnvYolo, "1")
	}
	logx.Infof("%s CLI configuration mounted", util.TitleCase(r.profile.Name))
}

func (r *Runtime) addAuthMount(mounts *mountAccumulator, authStore *backend.StoreRef) {
	if authStore == nil {
		return
	}
	authMountPath := r.containerHome + "/" + model.ContainerAuthDir
	mounts.AddStore(backend.PersistentStore{Kind: authStore.Kind, Key: authStore.Key, ContainerPath: authMountPath})
	mounts.AddEnv(model.EnvAuthDir, authMountPath)
	authFiles := r.profile.ProviderAuthFiles()
	if len(authFiles) > 0 {
		mounts.AddEnv(model.EnvAuthFiles, strings.Join(authFiles, ","))
	}
	// When the tool supports a dedicated credential-storage directory (e.g.
	// Claude's CLAUDE_SECURESTORAGE_CONFIG_DIR), point it at the shared auth
	// store. The tool then reads/writes its credential file and refresh lock
	// directly in the shared location, so concurrent sessions coordinate token
	// refreshes natively instead of racing per-session copies. The config-dir
	// symlink remains as a graceful fallback if the variable is unsupported.
	if env := r.profile.ProviderSecurestorageDirEnv(); env != "" {
		mounts.AddEnv(env, authMountPath)
	}
	logx.Infof("%s shared auth mounted", util.TitleCase(r.profile.Name))
}

func (r *Runtime) addFeatureAuthMounts(mounts *mountAccumulator, featureStores map[string]backend.StoreRef) {
	if len(featureStores) == 0 {
		return
	}
	var entries []string
	for _, feat := range r.features {
		store, ok := featureStores[feat.Name]
		if !ok {
			continue
		}
		mountPath := r.containerHome + "/" + model.ContainerFeatureAuthDir + "/" + feat.Name
		mounts.AddStore(backend.PersistentStore{Kind: store.Kind, Key: store.Key, ContainerPath: mountPath})
		entry := feat.Name + ":" + feat.ConfigDir + ":" + strings.Join(feat.AuthFiles, ",")
		entries = append(entries, entry)
		logx.Infof("%s feature auth mounted", util.TitleCase(feat.Name))
	}
	if len(entries) > 0 {
		mounts.AddEnv(model.EnvFeatureAuthMap, strings.Join(entries, "|"))
	}
}

func (r *Runtime) addEnvStore(mounts *mountAccumulator, envStore *backend.StoreRef) {
	if envStore == nil {
		return
	}
	mounts.AddStore(backend.PersistentStore{Kind: envStore.Kind, Key: envStore.Key})
}

func (r *Runtime) addDirenvMount(mounts *mountAccumulator) {
	if !util.PathExists(filepath.Join(r.project.Dir, ".envrc")) {
		return
	}
	mounts.AddEnv("HOST_PROJECT_DIR", r.project.Dir)
	hostDirenvAllow := filepath.Join(r.host.Home, ".local", "share", "direnv", "allow")
	if util.PathExists(hostDirenvAllow) {
		mounts.AddMount(bindMount(hostDirenvAllow, "/tmp/host_direnv_allow", true))
		logx.Infof("Host direnv approvals will be translated to container")
	}
}

func (r *Runtime) addGatewayCAMount(mounts *mountAccumulator) error {
	if !r.gatewayRuns() {
		return nil
	}
	store := tlsstore.New(config.HostTLSDir(r.host.Home))
	if err := store.EnsureCA(); err != nil {
		return fmt.Errorf("initialize gateway CA: %w", err)
	}
	mounts.AddMount(bindMount(store.CACertPath, model.AgentGatewayCACertPath, true))
	mounts.AddEnv(model.EnvGatewayCACertPath, model.AgentGatewayCACertPath)
	// Set on the container rather than only exported by the entrypoint, so
	// processes started with `docker exec` (IDE backends and what they spawn)
	// trust the gateway too. The entrypoint writes the bundle shortly after
	// start, so an exec racing it can briefly see a missing SSL_CERT_FILE;
	// NODE_EXTRA_CA_CERTS names the read-only mount and is never affected.
	mounts.AddEnv(model.EnvGatewayCABundlePath, model.AgentGatewayCABundlePath)
	mounts.AddEnv("SSL_CERT_FILE", model.AgentGatewayCABundlePath)
	mounts.AddEnv("REQUESTS_CA_BUNDLE", model.AgentGatewayCABundlePath)
	// Git's libcurl (GnuTLS on Debian) ignores SSL_CERT_FILE and reads the
	// system store, which the entrypoint cannot update as the session user.
	mounts.AddEnv("GIT_SSL_CAINFO", model.AgentGatewayCABundlePath)
	mounts.AddEnv("NODE_EXTRA_CA_CERTS", model.AgentGatewayCACertPath)
	return nil
}

// networkRestricted reports whether the session's network mode is restricted.
// An unresolvable policy counts as restricted so enforcement fails closed.
func (r *Runtime) networkRestricted() bool {
	resolved, err := r.resolveEffectivePolicy()
	if err != nil {
		logx.Warnf("Failed to resolve effective network policy: %v", err)
		return true
	}
	return resolved.Effective.Mode != model.NetworkModeUnrestricted
}

// gatewayRuns reports whether a gateway sidecar runs alongside the session:
// always in restricted mode, and in unrestricted mode unless disabled.
func (r *Runtime) gatewayRuns() bool {
	return r.networkRestricted() || !r.run.DisableGateway
}

func (r *Runtime) resolveEffectivePolicy() (policy.ResolveResult, error) {
	if r.policyResolved {
		return r.policyResult, r.policyErr
	}
	r.policyResolved = true

	tool := strings.TrimSpace(r.profile.Name)
	if tool == "" {
		policyPath := network.GlobalPolicyPath(r.host.Home)
		globalPolicy, err := network.LoadPolicy(policyPath)
		if err != nil {
			r.policyErr = fmt.Errorf("load global policy %s: %w", policyPath, err)
			return policy.ResolveResult{}, r.policyErr
		}
		r.policyResult = policy.ResolveResult{
			GlobalPolicy: globalPolicy,
			Effective:    r.sessionNetworkInputs().Merge(network.MergeConfig{GlobalPolicy: globalPolicy}),
		}
		return r.policyResult, nil
	}

	session := r.sessionNetworkInputs()
	resolver := policy.NewEffectiveResolver(r.paths, r.host.Home)
	resolved, err := resolver.Resolve(policy.ResolveInput{
		ProjectDir:  r.project.Dir,
		ProjectHash: r.project.Hash,
		Tool:        tool,
		Session:     &session,
	})
	if err != nil {
		r.policyErr = err
		return policy.ResolveResult{}, err
	}
	r.policyResult = resolved
	return resolved, nil
}

func (r *Runtime) addToolSettingsTemplate(mounts *mountAccumulator) {
	if r.profile.SettingsFile == "" {
		return
	}

	mounts.AddEnv(model.EnvToolSettingsTemplate, "/usr/local/share/enclave/templates/"+r.profile.SettingsFile)
	if r.yoloEnabled {
		mounts.AddEnv(model.EnvYolo, "1")
	}
	if settingsTarget := strings.TrimSpace(r.profile.SettingsTarget); settingsTarget != "" {
		mounts.AddEnv(model.EnvToolSettingsTarget, resolveContainerProfilePath(r.containerHome, settingsTarget))
	} else {
		logx.Warnf("%s settings_file is set but settings_target is empty", util.TitleCase(r.profile.Name))
	}
}

func (r *Runtime) envFileValues() []string {
	file, err := util.OpenRegularFile(r.project.Dir, ".env", true)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		logx.Warnf("Ignoring project .env: %v", err)
		return nil
	}
	defer func() { _ = file.Close() }()
	values, err := util.ParseEnvAssignments(file)
	if err != nil {
		logx.Warnf("Failed to read .env file: %v", err)
		return nil
	}
	kept, reserved := model.FilterReservedEnv(values)
	warnReservedEnvKeys("project .env", reserved)
	return slices.DeleteFunc(kept, func(value string) bool {
		key, _, _ := strings.Cut(value, "=")
		if model.IsProxyOrTLSTrustEnvKey(key) {
			logx.Warnf("Ignoring project .env key %q: proxy and TLS trust settings are not taken from the project .env", key)
			return true
		}
		return false
	})
}

func warnReservedEnvKeys(source string, keys []string) {
	for _, key := range keys {
		logx.Warnf("Ignoring %s key %q: reserved for Enclave", source, key)
	}
}

func (r *Runtime) logEnvFileLoaded(values []string) {
	if len(values) == 0 {
		return
	}
	keys := make([]string, 0, len(values))
	for _, value := range values {
		key, _, _ := strings.Cut(value, "=")
		keys = append(keys, key)
	}
	logx.Warnf(".env file loaded into container (keys: %s)", strings.Join(keys, ", "))
}

func formatEnvContent(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var builder strings.Builder
	for _, key := range keys {
		value := values[key]
		if value == "" {
			continue
		}
		builder.WriteString(key)
		builder.WriteString("=")
		builder.WriteString(value)
		builder.WriteString("\n")
	}
	return builder.String()
}

func (r *Runtime) logCredentials(state model.AuthState) {
	hasEnvCredential := state.HasAnyEnvCredential()
	hasSession := state.HasAnySession()
	if hasEnvCredential && hasSession {
		logx.Successf("Credentials: Both env credential and subscription/session are present")
		return
	}
	if hasEnvCredential {
		logx.Successf("Credentials: Env credential is present")
		return
	}
	if hasSession {
		logx.Successf("Credentials: Subscription/session is present")
		return
	}
	logx.Warnf("Credentials: No env credential or session found. You may need to log in.")
}

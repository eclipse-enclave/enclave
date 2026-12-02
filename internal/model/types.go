// Copyright (C) 2026 EclipseSource GmbH and others.
//
// This program and the accompanying materials are made available under the
// terms of the MIT License, which is available in the project root.
//
// SPDX-License-Identifier: MIT

package model

import (
	"sort"
	"strings"
)

// Release channels a standalone enclave binary is published on and can update
// itself from.
const (
	UpdateChannelRolling = "rolling"
	UpdateChannelStable  = "stable"
)

// UpdateChannels lists the valid update_channel values.
var UpdateChannels = []string{UpdateChannelStable, UpdateChannelRolling}

type RunOptions struct {
	Tool                     string
	Backend                  string
	AutoUpdate               bool
	UpdateChannel            string
	DisabledCommands         []string
	HostConfig               string
	SkillsValidation         string
	HostConfigPaths          []string
	YoloOverride             *bool
	ConfigDefaultYolo        *bool
	Persist                  bool
	Ephemeral                bool
	AllowAllNetwork          bool
	DisableGateway           bool
	Ports                    []string
	AddDirs                  []string
	AddReadonlyDirs          []string
	AddSensitiveDirs         []string
	AddReadonlySensitiveDirs []string
	SensitiveDirExceptions   []string
	AllowSensitiveMounts     bool
	ProjectMount             string
	WorktreeMetadata         string
	AllowDomains             []string
	BridgePorts              []string
	Shell                    bool
	Admin                    bool
	SessionTint              string
	HostEnv                  map[string]string
	Timezone                 string
	CmdArgs                  []string
	NoHistory                bool
	NoMemory                 bool
	ImageInbox               bool
	NoCache                  bool
	NetworkLog               string
	Verbose                  bool
	AllowRoot                bool
	Background               bool
	SessionName              string
	AllRunning               bool
	NoApply                  bool
	Force                    bool
}

// MemoryDisabled reports whether this run must not use or generate agent
// memory: an explicit --no-memory, or an ephemeral session, whose writes would
// otherwise land in the discarded per-session config store. The memory mount
// and the tool's noMemoryArgs both follow this single predicate.
func (r RunOptions) MemoryDisabled() bool {
	return r.NoMemory || r.Ephemeral
}

type AuthOptions struct {
	ResetAuth    bool
	NoAPIKey     bool
	PassAPIKey   bool
	PassEnv      []string
	AuthScope    string
	AuthName     string
	SecretsScope string
}

type BuildOptions struct {
	ForceRebuild    bool
	NoRebuild       bool
	ForceBaseImage  bool
	BaseImage       string
	Devcontainer    bool
	ImageName       string
	ImageNameSet    bool
	Slim            bool
	Features        []string
	UseRemoteUser   bool
	CacheFrom       []string
	BuildUID        string
	BuildGID        string
	RuntimeUIDRemap bool
	BuildxCacheDir  string
	BuildxCacheFrom []string
	BuildxCacheTo   []string
	Progress        string
}

type CleanupOptions struct {
	CleanupAll        bool
	CleanupEphemeral  bool
	CleanupKeepCache  bool
	CleanupKeepHist   bool
	CleanupKeepMemory bool
	CleanupKeepAuth   bool
	CleanupBuildCache bool
	CleanupDryRun     bool
}

// PSOptions carries arguments for the host-side `ps` container-listing command.
type PSOptions struct {
	// PSAll includes stopped containers in the listing, not just running ones.
	PSAll bool
	// PSJSON emits a JSON array instead of the human-readable table.
	PSJSON bool
}

// UpdateOptions carries arguments for the build-only `update` command.
type UpdateOptions struct {
	// UpdateTools is the list of tools whose images should be rebuilt with a
	// forced agent CLI update. Empty means the resolved default tool.
	UpdateTools []string
}

// ImgOptions carries the source of `img import` (the host clipboard by
// default, a screenshot, a file, or stdin) and its explicit target.
type ImgOptions struct {
	ImgFile       string
	ImgStdin      bool
	ImgScreenshot bool
	// ImgNoClipboard keeps the container path off the host clipboard.
	ImgNoClipboard bool
	// ImgSession names the session whose project receives the import; empty
	// leaves the choice to the working directory or the only candidate.
	ImgSession string
	// ImgJSON prints a successful import as a JSON envelope.
	ImgJSON bool
}

type Options struct {
	RunOptions
	AuthOptions
	BuildOptions
	CleanupOptions
	UpdateOptions
	PSOptions
	ImgOptions
	Sources OptionSources
	// Origins, ListProblems, and DroppedRemovals are filled by option
	// resolution; never part of provenance.
	Origins         ListOrigins
	ListProblems    []ListProblem
	DroppedRemovals []DroppedRemoval
}

type RuntimeConfig struct {
	Paths                 Paths
	Host                  Host
	Project               Project
	Profile               Profile
	Run                   RunOptions
	Auth                  AuthOptions
	Build                 BuildOptions
	RunSources            RunOptionSources
	Handler               RuntimeHandler
	Devcontainer          *DevcontainerConfig
	ValidatedDirs         []string
	ValidatedReadonlyDirs []string
	// CLIPassEnv holds the pass_env keys named on the command line, which may
	// forward a secret --no-api-key suppresses; configured keys may not.
	CLIPassEnv       map[string]bool
	YoloEnabled      bool
	Features         []Extension
	UserCommandMount *UserCommandMount
	Provenance       map[string]any
}

// UserCommandMount describes the read-only bind mount that exposes the host
// session command tree (~/.config/enclave/commands/session) inside the container at
// a fixed neutral path (UserCommandsContainerDir), independent of the host home
// layout. It is populated only for `enclave <name>` session commands.
type UserCommandMount struct {
	HostDir       string
	ContainerPath string
}

type RuntimeHandler interface {
	PortHints(ctx RunContext) []string
	LoopbackPorts(ctx RunContext) []string
	ValidateRun(ctx RunContext) error
}

type RunContext struct {
	Host       Host
	Project    Project
	Profile    Profile
	Run        RunOptions
	Auth       AuthOptions
	AuthState  AuthState
	Build      BuildOptions
	RunSources RunOptionSources
	// SkippedPortHints lists the ports from PortHints that were left unmapped
	// because the host port is in use.
	SkippedPortHints []string
}

// NetworkLogView holds the flags of `enclave network log`. Scope flags that
// already exist on Options (--tool, --all-running) are not duplicated here.
type NetworkLogView struct {
	Follow  bool
	Summary bool
	JSON    bool
	// Since is a duration ("10m"), an RFC3339 timestamp, or "session".
	Since   string
	Verdict string
	Domain  string
	Type    string
	// Session limits output to one gateway, named by its container.
	Session string
	// ShowCapture prints the full capture with this ID instead of events.
	ShowCapture string
}

type ConfigView struct {
	// Mode selects the config output view: "matrix" (default), "effective",
	// "diff", or "source".
	Mode string
	JSON bool
}

const (
	MemoryScopeProject = "project"
	MemoryScopeSession = "session"
)

// ResolveMemoryScope maps an undeclared memory scope onto the default, so no
// consumer has to re-derive what an empty value means. Profiles are normalized
// at load; this also serves the readers that see the raw spec document.
func ResolveMemoryScope(scope string) string {
	if strings.TrimSpace(scope) == "" {
		return MemoryScopeProject
	}
	return scope
}

type Profile struct {
	Name                string                  `json:"name"`
	Command             string                  `json:"command"`
	ContinueArgs        []string                `json:"continue_args,omitempty"`
	ResumeArgs          []string                `json:"resume_args,omitempty"`
	YoloFlag            string                  `json:"yolo_flag"`
	YoloEnabled         *bool                   `json:"yolo_enabled"`
	ConfigDir           string                  `json:"config_dir"`
	SkillsDir           string                  `json:"skills_dir,omitempty"`
	MemoryDir           string                  `json:"memory_dir,omitempty"`
	MemoryScope         string                  `json:"memory_scope,omitempty"`
	NoMemoryArgs        []string                `json:"no_memory_args,omitempty"`
	StatePaths          []string                `json:"state_paths,omitempty"`
	SharedAuthDirs      []string                `json:"shared_auth_dirs,omitempty"`
	SettingsFile        string                  `json:"settings_file"`
	SettingsTarget      string                  `json:"settings_target"`
	PassthroughPaths    []string                `json:"passthrough_paths,omitempty"`
	QEMUMinMemoryMiB    int                     `json:"qemu_min_memory_mib,omitempty"`
	QEMUStoreCacheMmap  bool                    `json:"qemu_store_cache_mmap,omitempty"`
	Ports               []PortConfig            `json:"ports,omitempty"`
	CallbackPorts       []CallbackPortConfig    `json:"callback_ports,omitempty"`
	Caches              []CacheConfig           `json:"caches,omitempty"`
	Providers           []ProviderConfig        `json:"providers"`
	Secrets             map[string]SecretConfig `json:"secrets,omitempty"`
	HostConfigDir       string                  `json:"host_config_dir"`
	HostCredentialsFile string                  `json:"host_credentials_file"`
	HostOAuthJSON       string                  `json:"host_oauth_json"`
	PostStart           *PostStartActions       `json:"post_start,omitempty"`
	// AllowedDomains and EnvVariables are populated from spec.yaml's
	// network.allowedDomains / environment.variables for runtime use.
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	// DeniedDomains is populated from spec.yaml's network.deniedDomains. A denied
	// domain is blackholed even when a broader allow (e.g. a parent wildcard)
	// would otherwise resolve it; deny wins via dnsmasq's most-specific match.
	// Internal-only, like AllowedDomains.
	DeniedDomains []string          `json:"deniedDomains,omitempty"`
	EnvVariables  map[string]string `json:"environment,omitempty"`
	// ProxyManaged lists container env-var names that must be injected as
	// secret-release placeholders (populated from spec.yaml's
	// environment.proxyManaged) so the network proxy swaps them for the real
	// secret at request time. When a release-eligible secret has any of its
	// aliases listed here, only those aliases carry the placeholder; the rest
	// receive the raw value. Internal-only, like AllowedDomains/EnvVariables.
	ProxyManaged []string `json:"proxyManaged,omitempty"`
}

// CacheConfig declares one persistent per-project cache directory: Name is the
// subdirectory under the enclave-managed host project cache dir, Target the
// container path it is bind-mounted at, relative to the container home. Specs
// never name a host path.
type CacheConfig struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// ContainerHomeConfigFiles are the home-relative config files every session
// bind-mounts from the per-project home-config store (the host filename is the
// name without the leading dot; see runtime.addToolConfigMounts).
var ContainerHomeConfigFiles = []string{
	".npmrc", ".yarnrc", ".yarnrc.yml", ".bunfig.toml", ".node_repl_history",
}

// PostStartActions describes side effects to perform once the container is
// running. Currently used to auto-launch a host IDE attached to the container
// (e.g. Theia / Theia-Next).
type PostStartActions struct {
	// OpenIDE names the host IDE to launch. Supported values: "theia",
	// "theia-next". Empty means no IDE launch.
	OpenIDE string `json:"open_ide,omitempty"`
}

type SecretConfig struct {
	EnvVars []string             `json:"env_vars"`
	Release *SecretReleaseConfig `json:"release,omitempty"`
	APIKey  *bool                `json:"api_key,omitempty"`
	// File names an optional host file the secret can be sourced from, in
	// addition to EnvVars. Priority (env-first | file-first) orders the env
	// aliases against the file; empty means env-first.
	File     *SecretFileSource `json:"file,omitempty"`
	Priority string            `json:"priority,omitempty"`

	Placeholder *SecretPlaceholderConfig `json:"placeholder,omitempty"`
}

// SecretFileSource sources a secret from a host file rather than an env var.
// Parser is "" (raw trimmed contents) or "json:<dot.path>" (JSON extraction).
type SecretFileSource struct {
	Path   string `json:"path"`
	Parser string `json:"parser,omitempty"`
}

type SecretReleaseConfig struct {
	HTTP *HTTPSecretReleaseConfig `json:"http,omitempty"`
}

type HTTPSecretReleaseConfig struct {
	Hosts  []string `json:"hosts"`
	Header string   `json:"header"`
	Format string   `json:"format,omitempty"`
	// RequiredValuePrefix limits gateway protection to a supported credential type.
	RequiredValuePrefix string `json:"required_value_prefix,omitempty"`
	// HostsFromSecret names another secret id whose resolved value is a host.
	// When that secret resolves, its value replaces Hosts for this release
	// rule; see spec.yaml network.serviceAuth.hostsFromCredential.
	HostsFromSecret string `json:"hosts_from_secret,omitempty"`
}

// ReleaseHosts returns the sorted, deduplicated HTTP release hosts declared
// across secrets. These are the hosts the gateway proxy injects credentials
// for (spec.yaml network.serviceDomains / serviceAuth), so a session must be
// able to resolve them: callers union them into the allow set, otherwise a
// service declared only via serviceDomains would carry a release rule for a
// host the sandbox can never reach.
func ReleaseHosts(secrets map[string]SecretConfig) []string {
	seen := map[string]struct{}{}
	hosts := make([]string, 0)
	for _, sc := range secrets {
		if sc.Release == nil || sc.Release.HTTP == nil {
			continue
		}
		for _, host := range sc.Release.HTTP.Hosts {
			if _, ok := seen[host]; ok {
				continue
			}
			seen[host] = struct{}{}
			hosts = append(hosts, host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

type AuthSessionConfig struct {
	Mode   string             `json:"mode"`
	Checks []AuthSessionCheck `json:"checks"`
}

type AuthSessionCheck struct {
	File    string `json:"file"`
	Type    string `json:"type"`
	Pointer string `json:"pointer,omitempty"`
}

type ProviderConfig struct {
	Name              string             `json:"name"`
	CredentialSecrets []string           `json:"credential_secrets,omitempty"`
	AuthFiles         []string           `json:"auth_files,omitempty"`
	AuthSession       *AuthSessionConfig `json:"auth_session,omitempty"`
	OAuthPorts        []OAuthPortConfig  `json:"oauth_ports,omitempty"`
	// SecurestorageDirEnv, when set, names an environment variable the tool
	// reads to locate its credential-storage directory independently of its
	// main config directory. enclave points it at the shared auth store so
	// the tool reads/writes its credential file (and any refresh lock) directly
	// in the shared location, enabling native cross-session credential
	// coordination instead of per-session copies. Used by Claude's
	// CLAUDE_SECURESTORAGE_CONFIG_DIR.
	SecurestorageDirEnv string `json:"securestorage_dir_env,omitempty"`
}

type OAuthPortConfig struct {
	Port                            string `json:"port"`
	AutoHintWhenNoSession           *bool  `json:"auto_hint_when_no_session,omitempty"`
	RequireMappingWhenNoCredentials *bool  `json:"require_mapping_when_no_credentials,omitempty"`
}

// CallbackPortConfig declares a loopback callback port of a tool, such as an
// OAuth redirect listener the tool binds to 127.0.0.1 inside the container.
// Sessions that start the tool publish it as 127.0.0.1:P:P and forward it to
// the container's loopback interface, because the port is part of the
// redirect URI the host browser follows. OnConflict decides what happens when
// the host port is taken: skip it, or move to the next free port and tell the
// tool through PortEnv.
type CallbackPortConfig struct {
	Port       int    `json:"port"`
	Label      string `json:"label,omitempty"`
	OnConflict string `json:"on_conflict,omitempty"`
	PortEnv    string `json:"port_env,omitempty"`
}

// Conflict modes for CallbackPortConfig.OnConflict. An empty value is treated
// as CallbackPortConflictSkip.
const (
	CallbackPortConflictSkip     = "skip"
	CallbackPortConflictNextFree = "nextFree"
)

// CallbackPortSearchRange is how many ports above the declared one a nextFree
// callback port tries before it is skipped.
const CallbackPortSearchRange = 64

// PortConfig declares a container port a tool or feature publishes to the
// host. Entries with Publish true are bound on the run path (loopback by
// default; on the gateway container under network isolation, the tool
// container otherwise). HostAllocation selects how the host port is chosen:
// "fixed" (the default) mirrors the container port, while "auto" requests an
// OS-assigned host port (Docker's "0" sentinel) so concurrent sessions do not
// contend for the same host port.
type PortConfig struct {
	Container      int    `json:"container"`
	HostAllocation string `json:"host_allocation,omitempty"`
	Publish        bool   `json:"publish,omitempty"`
	Label          string `json:"label,omitempty"`
	OpenURL        string `json:"open_url,omitempty"`
}

// Host-port allocation modes for PortConfig.HostAllocation. An empty value is
// treated as HostAllocationFixed.
const (
	HostAllocationFixed = "fixed"
	HostAllocationAuto  = "auto"
)

// PortHostPlaceholder is substituted with the resolved host port when rendering
// a PortConfig.OpenURL.
const PortHostPlaceholder = "{host_port}"

// YoloEnabledValue resolves an optional yoloEnabled flag: unset defaults to
// true, so a bare yoloFlag is enough to bypass the agent's per-action approval
// step.
func YoloEnabledValue(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

func (p Profile) YoloEnabledValue() bool {
	return YoloEnabledValue(p.YoloEnabled)
}

type Extension struct {
	Type        string   `json:"type"`
	Name        string   `json:"name"`
	DisplayName string   `json:"display_name,omitempty"`
	Description string   `json:"description,omitempty"`
	AptPackages []string `json:"apt_packages,omitempty"`
	NeedsRoot   bool     `json:"needs_root,omitempty"`
	// InstallCommandUsers is the user field of each commands.install entry, in
	// order. Its presence marks a mixin as using declarative install steps; a
	// root entry forces the root build phase.
	InstallCommandUsers []string                `json:"install_command_users,omitempty"`
	DefaultEnabled      bool                    `json:"default_enabled,omitempty"`
	DefaultIncluded     bool                    `json:"default_included,omitempty"`
	Priority            int                     `json:"priority,omitempty"`
	ConfigDir           string                  `json:"config_dir,omitempty"`
	AuthFiles           []string                `json:"auth_files,omitempty"`
	Secrets             map[string]SecretConfig `json:"secrets,omitempty"`
	// AllowedDomains/DeniedDomains/EnvVariables/ProxyManaged mirror the
	// same-named Profile fields for mixins: populated from a mixin spec.yaml's
	// network/environment blocks and consumed by the session runtime (env
	// injection, network policy merge, placeholder selection), so a service
	// mixin can declare its own reachability and env without relying on the
	// tool spec. Internal-only, like the Profile counterparts.
	AllowedDomains []string          `json:"allowedDomains,omitempty"`
	DeniedDomains  []string          `json:"deniedDomains,omitempty"`
	EnvVariables   map[string]string `json:"environment,omitempty"`
	ProxyManaged   []string          `json:"proxyManaged,omitempty"`
	// Ports mirrors Profile.Ports for mixins: declared entries with Publish
	// true are bound for sessions that enable the feature, flowing through the
	// same resolution as a user-supplied -p.
	Ports []PortConfig `json:"ports,omitempty"`
	// Caches mirrors Profile.Caches for mixins: declared per-project cache
	// mounts join the built-in list for sessions that enable the feature.
	Caches []CacheConfig `json:"caches,omitempty"`
}

func (e Extension) IsMixin() bool   { return e.Type == ExtensionKindMixin }
func (e Extension) IsSandbox() bool { return e.Type == ExtensionKindSandbox || e.Type == "" }

type Paths struct {
	AppRoot           string
	Dockerfile        string
	Entrypoint        string
	GatewayDockerfile string
	GatewayEntrypoint string
	ExtensionsDir     string
	ToolsDir          string // extensions/tools/
	FeaturesDir       string // extensions/features/
	UserExtensionsDir string // ~/.config/enclave/extensions/
	UserToolsDir      string // ~/.config/enclave/extensions/tools/
	UserFeaturesDir   string // ~/.config/enclave/extensions/features/
	// UserCommandExtensionsDir holds command extensions. There are no built-in
	// ones, so it has no counterpart under ExtensionsDir.
	UserCommandExtensionsDir string // ~/.config/enclave/extensions/commands/
	AllowlistsDir            string // For gateway allowlist fragments (shared across extensions)
	BuildScriptsDir          string // Docker weaving scripts copied into image during build
}

type Project struct {
	Dir     string
	RealDir string
	Hash    string
	Name    string
}

type Host struct {
	Home string
	UID  string
	GID  string
}

type DevcontainerConfig struct {
	WorkspaceFolder    string
	WorkspaceMount     string
	RemoteUser         string
	ContainerEnv       map[string]string
	RunArgs            []string
	Mounts             []string
	PostCreateCommand  string
	PostStartCommand   string
	UpdateRemoteUserID *bool
	ForwardPorts       []string
}

const (
	AppName = "enclave"
	// ToolAuto is the unset tool value: a command that needs a tool asks once
	// which agent to use and saves the answer when it can, and fails naming
	// --tool and the "tool" key when it cannot.
	ToolAuto = "auto"
	// AppID is the reverse-DNS application identifier. It names the app-specific
	// host directories on platforms that follow that convention (macOS
	// Library/Application Support and Library/Caches).
	AppID                   = "org.eclipse." + AppName
	HostnamePrefix          = AppName + "-"
	ContainerUser           = "agent"
	ContainerHome           = "/home/" + ContainerUser
	ContainerAuthDir        = "." + AppName + "-auth"
	ContainerFeatureAuthDir = "." + AppName + "-feature-auth"
	// ContainerHistoryDir is the home-relative mount point of the shell-history store.
	ContainerHistoryDir = ".shell_history"
	// ContainerSSHDir is the home-relative mount point of the read-only host SSH mount.
	ContainerSSHDir = ".ssh"
	// UserCommandsContainerDir is the fixed, home-layout-neutral path where the
	// host session command tree is mounted read-only inside the container.
	UserCommandsContainerDir = "/opt/" + AppName + "/commands"
	// ContainerImageInboxDir is where an inbox-enabled session sees its
	// project's image inbox, read-only.
	ContainerImageInboxDir = "/mnt/host-images"
	// ImageInboxMaxBytes caps an imported host image at 10 MiB: enough for real
	// screenshots, small enough to reject payloads that are clearly not one.
	ImageInboxMaxBytes = 10 << 20
	ImageName          = AppName + ":latest"
	AlpineImage        = "alpine@sha256:be2656061b536c1883c4034790e21d0a09c5aaaf51968b89368a3c0371ea2c9a"
	HashLength         = 12
	DetachKeysDefault  = `ctrl-\`
)

const (
	LabelHash       = AppName + ".hash"
	LabelVersion    = AppName + ".version"
	LabelBuilt      = AppName + ".built"
	LabelAgent      = AppName + ".agent"
	LabelEphemeral  = AppName + ".ephemeral"
	LabelBackground = AppName + ".background"
	LabelSession    = AppName + ".session"
	LabelWorktree   = AppName + ".worktree"
	// LabelProjectDir records the absolute, symlink-resolved project directory
	// for a session. Unlike LabelWorktree (which carries the directory as it was
	// passed on the command line), this always holds the canonical path. It is
	// currently surfaced only to `ps --json` consumers; internal matching (e.g.
	// exec.go) still keys off LabelWorktree.
	LabelProjectDir = AppName + ".project_dir"
	LabelConfigKey  = AppName + ".config_key"
	LabelYolo       = AppName + ".yolo"
	// LabelImageInbox marks a session that mounts its project's image inbox.
	// Inbox sweeps and `img import` rely on it, so unlike LabelOptions it must
	// be present whenever the inbox is mounted.
	LabelImageInbox = AppName + ".image_inbox"
	// LabelOptions stores a session's provenance, the session-affecting
	// option values, as compact JSON. It is storage only; `ps --json` is the
	// contract.
	LabelOptions = AppName + ".options"
)

const (
	TemplatesDir           = "templates"
	HomeConfigDirName      = "home-config"
	SkillsDirName          = "skills"
	ConfigBaseDirName      = "config-base"
	GeneratedSkillsDirName = "skills-generated"
	GeneratedConfigDirName = "config-generated"
)

const (
	DevcontainerDir      = ".devcontainer"
	DevcontainerFilename = "devcontainer.json"
)

const (
	AuthScopeShared  = "shared"
	AuthScopeProject = "project"
)

const (
	HostConfigNone        = "none"
	HostConfigPassthrough = "passthrough"
)

const (
	SkillsValidationStrict = "strict"
	SkillsValidationAgent  = "agent"
)

const (
	ProjectMountWritable = "writable"
	ProjectMountReadonly = "readonly"
)

const (
	WorktreeMetadataFollow   = "follow"
	WorktreeMetadataReadonly = "readonly"
	WorktreeMetadataNone     = "none"
)

const (
	NetworkModeRestricted   = "restricted"
	NetworkModeUnrestricted = "unrestricted"
	NetworkLogCoarse        = "coarse"
	NetworkLogRequests      = "requests"
	NetworkLogFull          = "full"
)

const (
	SecretsScopeProject = "project"
	SecretsScopeGlobal  = "global"
	SecretsScopeBoth    = "both"
)

const (
	BuildProgressQuiet   = "quiet"
	BuildProgressCompact = "compact"
	BuildProgressVerbose = "verbose"
)

const (
	AuthSessionModeAny = "any"
	AuthSessionModeAll = "all"
)

// Credential-source priority: orders a secret's env aliases against its file
// source. env-first (the default) consults env aliases before the file;
// file-first consults the file first.
const (
	SecretPriorityEnvFirst  = "env-first"
	SecretPriorityFileFirst = "file-first"
)

// SelectionDefault is the keyword for "all default-enabled" features.
// FeatureSelectionAll ("all") means literally every feature.
// Images are always per-tool; there is no image-mode selector.
const (
	SelectionDefault    = "default"
	FeatureSelectionAll = "all"
)

// Extension kind discriminator values, matching the public spec.yaml
// `kind: sandbox|mixin|command` tokens. These are the canonical (and only
// accepted) values for Extension.Type. sandbox and mixin come from the sbx kit
// format; command is enclave-native, since sbx has no host commands.
const (
	ExtensionKindSandbox = "sandbox"
	ExtensionKindMixin   = "mixin"
	ExtensionKindCommand = "command"
)

const (
	InstallScriptFilename = "install.sh"
	// ExtensionSourceFilename is the provenance sidecar the extension
	// installer writes into a managed user extension directory. It is
	// deliberately excluded from the docker build context and from the image
	// identity hash, so re-pinning to a new commit with identical content does
	// not force a rebuild.
	ExtensionSourceFilename   = ".enclave-source.json"
	CheckUpdateScriptFilename = "check-update.sh"
	AllowlistFilename         = "gateway-allowlist.conf"
	DefaultExtensionPriority  = 100
)

// Directories an extension may carry. entrypoint.sh runs the entrypoint
// scripts and stages the files/ payloads at container start, so these names are
// a contract with the shell rather than a choice this package makes;
// TestExtensionLayoutMatchesShell pins them.
const (
	ExtensionFilesDir          = "files"
	ExtensionFilesHomeDir      = "home"
	ExtensionFilesWorkspaceDir = "workspace"
	ExtensionGoDir             = "go"
	ToolEntrypointDir          = "entrypoint.d"
	FeatureEntrypointDir       = "feature-entrypoint.d"
)

// The layout of a command tree, shared by the user's own
// ~/.config/enclave/commands/ and the commands/ an installed extension ships,
// so host/ and session/ mean the same thing wherever they appear.
//
// An extension's commands/ is host-side alone: it is kept out of the build
// context and the image identity hash, so editing a command never forces a
// rebuild and the script never lands in the image. Only host/ is read there,
// because session commands are mounted into the container from one fixed host
// directory (UserCommandsContainerDir).
const (
	CommandsDirName        = "commands"
	CommandsHostDirName    = "host"
	CommandsSessionDirName = "session"
)

// The envsubst allowlist runtime-assets/kit-init.sh applies to an initFiles
// path: WORKDIR is bound to the project directory, while HOME and USER come
// from the container environment. A variable outside this set is left literal,
// so it resolves like any other path segment.
const (
	KitInitWorkdirVar = "WORKDIR"
	KitInitHomeVar    = "HOME"
	KitInitUserVar    = "USER"
)

// KitInitSubstitutedVars is the whole allowlist, in the order kit-init.sh
// passes it to envsubst.
var KitInitSubstitutedVars = []string{KitInitWorkdirVar, KitInitHomeVar, KitInitUserVar}

const (
	GatewayImageTagLatest     = "latest"
	GatewayImagePrefix        = AppName + "-gateway-"
	GatewayContainerSuffix    = "-gateway"
	GatewayLabelManaged       = AppName + ".gateway"
	GatewayLabelHash          = AppName + ".gateway.hash"
	GatewayLabelAgent         = LabelAgent
	GatewayLabelProjectHash   = AppName + ".gateway.project_hash"
	GatewayLabelProjectDir    = AppName + ".gateway.project_dir"
	GatewayLabelWorkspaceHash = AppName + ".gateway.workspace_hash"
	GatewayLabelContainer     = AppName + ".gateway.container"
	// GatewayLabelMode names the network mode of an unrestricted gateway. A
	// gateway without it is restricted, including those started before it existed.
	GatewayLabelMode             = AppName + ".gateway.mode"
	SessionNetworkSuffix         = "-net"
	NetworkLabelManaged          = AppName + ".network"
	NetworkLabelContainer        = AppName + ".network.container"
	NetworkLabelProjectHash      = AppName + ".network.project_hash"
	GatewayAllowlistsDir         = "/etc/dnsmasq.allowlists"
	DNSMasqConfigDir             = "/etc/dnsmasq.d"
	GatewayDomainsConfigExt      = ".conf"
	GatewayAllowlistFilename     = AllowlistFilename
	GatewayAllowlistOverridePath = DNSMasqConfigDir + "/allowlist.conf"
	GatewayConfigDir             = "/etc/enclave-gateway-config"
	GatewayConfigDNSMasqPath     = GatewayConfigDir + "/dnsmasq.conf"
	GatewayConfigDomainsPath     = GatewayConfigDir + "/domains.txt"
	GatewayConfigDeniedPath      = GatewayConfigDir + "/denied.txt"
	GatewayConfigMetaPath        = GatewayConfigDir + "/meta.json"
	GatewaySecretReleasePath     = "/etc/enclave/secret-releases.json" // #nosec G101 -- configuration file path, not a credential.
	GatewayTLSRootPath           = "/tls"
	GatewayTLSCACertPath         = GatewayTLSRootPath + "/ca.crt"
	GatewayTLSCAKeyPath          = GatewayTLSRootPath + "/ca.key"
	AgentGatewayCACertPath       = "/usr/local/share/ca-certificates/enclave-gateway.crt"
	// AgentGatewayCABundlePath is the system bundle plus the gateway CA, written
	// by the entrypoint at a fixed path so the container-level SSL_CERT_FILE can
	// name it for processes started with `docker exec`.
	AgentGatewayCABundlePath = "/tmp/enclave-ca/ca-certificates.crt"
)

// The gateway proxy listens on these loopback ports in the namespace the
// session shares, so the session cannot use them. gateway-entrypoint.sh
// redirects TCP 80 and 443 to them.
const (
	GatewayProxyHTTPPort  = 15080
	GatewayProxyHTTPSPort = 15443
)

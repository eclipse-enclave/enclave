# enclave-help

Ships the `enclave-help` agent skill, which answers questions about Enclave
from the documentation bundled at `/usr/share/doc/enclave/`. Enabled by
default. For usage, see
[Ask the agent about Enclave](../../../docs/tools.md#ask-the-agent-about-enclave).

**Priority**: 90

Every tool that declares `sandbox.skillsDir` receives the skill, including
tools installed from other repositories. The documentation itself is part of
the base image and stays available when the feature is off.

Turn the feature off with `--features -enclave-help` or
`"features": ["-enclave-help"]`. A plain `features` list, `--features none`,
and `slim` also drop it, because they replace the default set; see
[List options](../../../docs/configuration.md#list-options).

To replace the skill, put your own `enclave-help` in a shared or tool-specific
skills directory, which take precedence; see
[Managed skills](../../../docs/tool-config.md#managed-skills).

## Files

| File | Purpose |
|------|---------|
| `spec.yaml` | Feature manifest |
| `skills/enclave-help/SKILL.md` | The skill |

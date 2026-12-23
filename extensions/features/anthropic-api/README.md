# anthropic-api

Declares the Anthropic API key (`ANTHROPIC_API_KEY`) and the hosts it is
released to (`api.anthropic.com`, `*.anthropic.com`). It installs nothing.

Tools that include `anthropic` in `requires` get this feature in every session,
including under `--slim`. It cannot be selected with `--features`.

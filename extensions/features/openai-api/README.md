# openai-api

Declares the OpenAI API key (`OPENAI_API_KEY`) and the hosts it is released
to (`api.openai.com` and `*.openai.com`). It installs nothing.

Tools that include `openai` in `requires` get this feature in every session,
including under `--slim`. It cannot be selected with `--features`.

Codex keeps its own declaration because it also reads `CODEX_API_KEY`
before `OPENAI_API_KEY`.

# gemini-api

Declares the Gemini API key (`GEMINI_API_KEY`) and the host it is released
to (`generativelanguage.googleapis.com`). It installs nothing.

Tools that include `gemini` in `requires` get this feature in every session,
including under `--slim`. It cannot be selected with `--features`.

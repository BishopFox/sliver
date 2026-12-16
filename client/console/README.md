# client/console

## Overview

Renders the interactive console UI, logging, and terminal helpers for the client. Coordinates readline behavior, prompt styling, and message formatting.

## Go Files

- `command_fallback.go` – Resolves menu commands and completions.
- `connection.go` – Manages the console connection and background streams.
- `console.go` – Runs the console and selects the prompt style.
- `log.go` – Records structured command logs and interactive terminal output.
- `prompt_template.go` – Renders custom prompts with Go templates.
- `style.go` – Applies the theme to console text styles.

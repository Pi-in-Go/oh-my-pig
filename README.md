<p align="center">
  <img src="https://raw.githubusercontent.com/Pi-in-Go/oh-my-pig/main/assets/card.webp" alt="oh-my-pig — PiG Piglet" width="100%">
</p>

<h1 align="center">oh-my-pig</h1>

<p align="center">
  Unofficial Go homage to omp (oh-my-pi) as a fused PiG Piglet.
</p>

<p align="center">
  <a href="https://github.com/Pi-in-Go/oh-my-pig/actions/workflows/ci.yml"><img src="https://github.com/Pi-in-Go/oh-my-pig/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <img src="https://img.shields.io/badge/Go-1.26+-00ADD8" alt="Go: 1.26+">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue" alt="License: MIT"></a>
  <br>
  <a href="https://github.com/can1357/oh-my-pi"><img src="https://img.shields.io/badge/Upstream-oh--my--pi%20v19.9.1-8A2BE2" alt="Upstream: oh-my-pi v19.9.1"></a>
  <a href="https://pi-in-go.dev"><img src="https://img.shields.io/badge/PiG-pi--in--go.dev-25c99b" alt="PiG: pi-in-go.dev"></a>
</p>

---

`oh-my-pig` is an unofficial Go homage to [omp](https://github.com/can1357/oh-my-pi) (oh-my-pi `v19.9.1`, MIT, by Can Bölük and Stencil Labs) built as a single fused [PiG](https://github.com/Pi-in-Go/PiG) binary: omp's tools, prompt and commands as a Go extension, drawn natively in [Tern](https://stencil.so/tern) with omp's look.

Parity with omp is a goal, not a promise. [`piglets/oh-my-pig/PARITY.md`](piglets/oh-my-pig/PARITY.md) lists omp's surface and the state of each item here.

## Build and run

Requires Go 1.26+ and a matching `pig` binary with `PIG_SOURCE_ROOT` pointing at a PiG Git checkout.

```sh
rm -rf dist/staged
mkdir -p dist/staged/piglets/oh-my-pig/packages
cp -R piglets/oh-my-pig/. dist/staged/piglets/oh-my-pig/
cp -R components/oh-my-pig dist/staged/piglets/oh-my-pig/packages/oh-my-pig
sed 's|local:\.\./\.\./components/oh-my-pig|local:./packages/oh-my-pig|g' \
  piglets/oh-my-pig/piglet.yaml > dist/staged/piglets/oh-my-pig/piglet.yaml
sed 's|=> \.\./\.\./\.\./components/oh-my-pig/|=> ../packages/oh-my-pig/|' \
  piglets/oh-my-pig/frontend/go.mod > dist/staged/piglets/oh-my-pig/frontend/go.mod

pig piglet validate dist/staged/piglets/oh-my-pig/piglet.yaml
PIG_SOURCE_ROOT=/path/to/PiG pig piglet build dist/staged/piglets/oh-my-pig/piglet.yaml \
  --format binary --out ./oh-my-pig
./oh-my-pig
```

The second `sed` is needed because the frontend member imports the extension's `surface` package and names it by a relative path in `frontend/go.mod`.

## What is included

| Path | Role |
| --- | --- |
| `components/oh-my-pig` | Go extension with omp's tools, prompt, commands and settings, plus omp's themes |
| `piglets/oh-my-pig` | Piglet manifest, system prompt, frontend member (`frontend/`), `PARITY.md`, `TERN.md`, and the `proof/` harnesses that compare a build against omp |

The frontend member is a thin wrapper. The Tern drawing and omp's look live in pig-tern's frontend package in [pigpen](https://github.com/Pi-in-Go/pigpen) (`piglets/pig-tern/frontend`, the `omp_*.go` files, turned on with `Options.Omp`). `piglets/oh-my-pig/frontend/go.mod` pins that package by commit.

## Tern and opt-outs

Inside a direct [Tern](https://stencil.so/tern) pane (`TERM_PROGRAM=tern`, no multiplexer), `oh-my-pig` renders natively through the Tern Surface Protocol with the roles and node shapes omp sends, so Tern's built-in styles for omp apply. Outside Tern, PiG draws as usual.

- `PIG_TUI_NATIVE=0` or `TERN_TSP=0`: disable native Tern drawing.
- `PIG_DISABLE_HARNESS_DISCOVERY=1`: do not pick up omp's own plugins, MCP servers and skills from an existing omp setup.

## Test

The Go modules need PiG's SDK from a PiG checkout at the commit CI pins (`PIG_COMMIT` in `.github/workflows/ci.yml`):

```sh
cat > /tmp/oh-my-pig.work <<WORK
go 1.26.0
use (
  $PWD/components/oh-my-pig/extensions/oh-my-pig
  $PWD/piglets/oh-my-pig/frontend
)
replace github.com/Pi-in-Go/PiG/extensions/sdk => /path/to/PiG/extensions/sdk
WORK
export GOWORK=/tmp/oh-my-pig.work
go -C components/oh-my-pig/extensions/oh-my-pig test -count=1 ./...
go -C piglets/oh-my-pig/frontend test -count=1 ./...
python3 -B piglets/oh-my-pig/proof/test_oracle_harness.py
```

The harnesses that run a build side by side with omp are described in [`piglets/oh-my-pig/proof/README.md`](piglets/oh-my-pig/proof/README.md). They need an `omp` binary at `v19.9.1`.

## History

This code was developed in [pigpen](https://github.com/Pi-in-Go/pigpen) on the `feat/oh-my-pig` branch and moved here with its commits. Commits that only touched pig-tern's frontend package stayed in pigpen.

## Upstream and license

Unofficial homage; not affiliated with or endorsed by omp's authors, and they have not reviewed it. Licensed under [MIT](LICENSE). omp is MIT-licensed, copyright Can Bölük and Stencil Labs, Inc., and is a fork of pi by Mario Zechner. Upstream notices and pinned commits are in `components/oh-my-pig/CREDITS.md`, `components/oh-my-pig/provenance.json`, and `components/oh-my-pig/licenses/`.

## Trademark

Pig is an independent project inspired by Pi. Pi is a trademark of Earendil Inc. Pig is not affiliated with, endorsed by, or sponsored by Earendil Inc.

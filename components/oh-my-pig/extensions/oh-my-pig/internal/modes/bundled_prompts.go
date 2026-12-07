package modes

import (
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// Bundled prompt templates ported from upstream omp 19.4.7:
//   - /green    (packages/coding-agent/src/extensibility/custom-commands/bundled/ci-green/index.ts + prompts/ci-green-request.md)
//   - /review   (packages/coding-agent/src/extensibility/custom-commands/bundled/review/index.ts + prompts/review-*.md)
//   - /annotate (packages/coding-agent/src/extensibility/custom-commands/bundled/annotate/index.ts + prompts/text-review.md)
//   - /init     (packages/coding-agent/src/prompts/agents/init.md)

const bundledInitPrompt = `Use parallel ` + "`task`" + ` research agents: core src, tests, configs/build, scripts/docs; synthesize findings into one AGENTS.md.

<structure>
- **Project Overview**: purpose
- **Architecture & Data Flow**: high-level structure, key modules, data flow
- **Key Directories**: main source directories, purposes
- **Development Commands**: build, test, lint, run
- **Code Conventions & Common Patterns**: formatting, naming, error handling, async patterns, dependency injection, state management
- **Important Files**: entry points, config files, key modules
- **Runtime/Tooling Preferences**: required runtime (e.g., Bun vs Node), package manager, tooling constraints
- **Testing & QA**: test frameworks, running tests, coverage expectations
</structure>

<directives>
- MUST title document "Repository Guidelines"
- MUST use Markdown headings
- MUST concise and practical
- MUST focus on AI-assistant-relevant codebase help
- SHOULD include helpful examples: commands, paths, naming patterns
- SHOULD include relevant file paths
- MUST explicitly call out architecture and code patterns
- SHOULD omit code-structure-obvious information
</directives>

<output>
After analysis: MUST write AGENTS.md to project root.
</output>`

func renderGreenPrompt(branch, remote, headTag string) string {
	var b strings.Builder
	b.WriteString("<critical>\nMUST continue until current branch CI green; NEVER stop after one fix attempt.\n</critical>\n\n")
	b.WriteString("<instruction>\nSHOULD use `github` with `op: run_watch` and no other args, if available; else `gh` cli.\nWorkflow runs for current HEAD: source of truth after each push.\n</instruction>\n\n")
	b.WriteString("<procedure>\n")
	b.WriteString("1. Watch workflow runs for current HEAD commit.\n")
	b.WriteString("2. Failed run → inspect failing job output and logs.\n")
	b.WriteString("3. Identify root cause; make minimal correct fix.\n")
	b.WriteString("4. Run local verification if it reduces chance of another failed push.\n")
	if headTag != "" {
		fmt.Fprintf(&b, "5. Push branch and tag `%s` atomically: `git push --atomic %q %q \"+refs/tags/%s\"`.\n", headTag, remote, branch, headTag)
	} else {
		b.WriteString("5. Push branch.\n")
	}
	b.WriteString("6. Watch workflow runs for new HEAD commit.\n")
	b.WriteString("7. Repeat until workflow runs for latest HEAD commit succeed.\n")
	b.WriteString("</procedure>\n\n")
	b.WriteString("<caution>\nEach push: fresh CI attempt; immediately re-watch new HEAD.\nInsufficient watcher output → inspect underlying workflow or job context before code changes.\n</caution>\n")
	if headTag != "" {
		fmt.Fprintf(&b, "\n<instruction>\nPush branch/tag together: tag NEVER points at un-pushed or non-green commit. `--atomic`: branch/tag updates succeed or fail as one ref transaction; `+refs/tags/%s`: force-moves tag to new HEAD. NEVER push branch first and retag later.\n</instruction>\n", headTag)
	}
	b.WriteString("\n<critical>\nComplete only when workflow runs for latest HEAD commit succeed.\n")
	if headTag != "" {
		fmt.Fprintf(&b, "Latest HEAD commit MUST carry tag `%s`, pushed atomically with branch via `git push --atomic`.\n", headTag)
	}
	b.WriteString("</critical>")
	return b.String()
}

func renderReviewPrompt(args string) string {
	focus := strings.TrimSpace(args)
	if focus == "" {
		return "## Code Review Request\n\nMode: headless review request.\n\nDistribution: Use `task` with `agent: \"reviewer\"` and a `tasks` array; create exactly **1 reviewer task** for recent code changes."
	}
	return fmt.Sprintf("## Code Review Request\n\nMode: custom instructions.\n\n## Distribution\n\nUse `task`: `agent: \"reviewer\"`, `tasks` array. Create exactly **1 reviewer task**; assignment MUST include custom instructions.\n\n## Reviewer Instructions\n\nReviewer MUST:\n1. Follow custom instructions.\n2. Read referenced files/workspace context needed to evaluate them.\n3. Use incremental `yield` sections for findings and verdict fields; do NOT call a separate finding tool.\n\n## Custom Instructions\n\n%s", focus)
}

func (m *manager) handleGreenCommand(ctx sdk.Context, args string) error {
	branch := "HEAD"
	remote := "origin"
	headTag := ""
	if res, err := ctx.Exec("git", []string{"rev-parse", "--abbrev-ref", "HEAD"}); err == nil && res != nil && res.ExitCode == 0 {
		if v := strings.TrimSpace(res.Stdout); v != "" {
			branch = v
		}
	}
	if res, err := ctx.Exec("git", []string{"tag", "--points-at", "HEAD"}); err == nil && res != nil && res.ExitCode == 0 {
		for _, line := range strings.Split(res.Stdout, "\n") {
			if t := strings.TrimSpace(line); t != "" {
				headTag = t
				break
			}
		}
	}
	if branch != "" && branch != "HEAD" {
		if res, err := ctx.Exec("git", []string{"config", "--get", "branch." + branch + ".pushRemote"}); err == nil && res != nil && res.ExitCode == 0 && strings.TrimSpace(res.Stdout) != "" {
			remote = strings.TrimSpace(res.Stdout)
		} else if res, err := ctx.Exec("git", []string{"config", "--get", "branch." + branch + ".remote"}); err == nil && res != nil && res.ExitCode == 0 && strings.TrimSpace(res.Stdout) != "" {
			remote = strings.TrimSpace(res.Stdout)
		}
	}
	prompt := renderGreenPrompt(branch, remote, headTag)
	if extra := strings.TrimSpace(args); extra != "" {
		prompt += "\n\n" + extra
	}
	return ctx.SendUserMessage(prompt, "")
}

func (m *manager) handleReviewCommand(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" && ctx.HasUI() {
		choice, ok, err := ctx.Select("Select review target", []string{
			"1. Review uncommitted changes",
			"2. Review against a base branch",
			"3. Review a specific commit",
			"4. Custom review instructions",
		})
		if err != nil || !ok {
			return err
		}
		sel, _ := choice.(string)
		switch {
		case strings.HasPrefix(sel, "1."):
			trimmed = "Review uncommitted changes in the working tree."
		case strings.HasPrefix(sel, "2."):
			if baseVal, ok, _ := ctx.Input("Base branch to diff against", "main"); ok {
				if base, _ := baseVal.(string); strings.TrimSpace(base) != "" {
					trimmed = fmt.Sprintf("Review changes on the current branch compared to %s.", strings.TrimSpace(base))
				} else {
					return nil
				}
			} else {
				return nil
			}
		case strings.HasPrefix(sel, "3."):
			if shaVal, ok, _ := ctx.Input("Commit SHA to review", "HEAD"); ok {
				if sha, _ := shaVal.(string); strings.TrimSpace(sha) != "" {
					trimmed = fmt.Sprintf("Review commit %s.", strings.TrimSpace(sha))
				} else {
					return nil
				}
			} else {
				return nil
			}
		case strings.HasPrefix(sel, "4."):
			if customVal, ok, _ := ctx.Editor("Enter custom review instructions", "Review the following:\n\n"); ok {
				if custom, _ := customVal.(string); strings.TrimSpace(custom) != "" {
					trimmed = strings.TrimSpace(custom)
				} else {
					return nil
				}
			} else {
				return nil
			}
		}
	}
	prompt := renderReviewPrompt(trimmed)
	return ctx.SendUserMessage(prompt, "")
}

func (m *manager) handleAnnotateCommand(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		if !ctx.HasUI() {
			notifyWarn(ctx, "Text annotation requires the interactive UI or a file/text argument.")
			return nil
		}
		choice, ok, err := ctx.Select("Select content to annotate", []string{
			"1. Uncommitted diff",
			"2. File path to annotate",
			"3. Text prompt to annotate",
		})
		if err != nil || !ok {
			return err
		}
		sel, _ := choice.(string)
		switch {
		case strings.HasPrefix(sel, "1."):
			return m.handleReviewCommand(ctx, "Review and annotate uncommitted changes.")
		case strings.HasPrefix(sel, "2."):
			pVal, ok, _ := ctx.Input("File path to annotate", "")
			p, _ := pVal.(string)
			if !ok || strings.TrimSpace(p) == "" {
				return nil
			}
			trimmed = strings.TrimSpace(p)
		case strings.HasPrefix(sel, "3."):
			txtVal, ok, _ := ctx.Editor("Text prompt to annotate", "")
			txt, _ := txtVal.(string)
			if !ok || strings.TrimSpace(txt) == "" {
				return nil
			}
			trimmed = strings.TrimSpace(txt)
		}
	}
	prompt := fmt.Sprintf("# Feedback on %s\n\nReview and address the annotated feedback for: %s", firstNonEmptyLine(trimmed, 60), trimmed)
	return ctx.SendUserMessage(prompt, "")
}

func (m *manager) handleInitCommand(ctx sdk.Context, args string) error {
	prompt := bundledInitPrompt
	if extra := strings.TrimSpace(args); extra != "" {
		prompt += "\n\n" + extra
	}
	return ctx.SendUserMessage(prompt, "")
}

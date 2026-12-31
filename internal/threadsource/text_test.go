package threadsource

import (
	"strings"
	"testing"
)

func TestProseKeepsOrdinaryMessages(t *testing.T) {
	for in, want := range map[string]string{
		"Yes, publish, but only after the backup.":                                    "",
		"## Result\n\n**Done.** Two checks passed.\n\n1. First\n    more\n2. Second":  "",
		"| Album | Size |\n| --- | --- |\n| Spring | 12 |":                            "",
		"The \"Save\" button works in `gallery/list.go` 👩‍💻":                          "",
		"Press 'Save' and open the “Album sizes” tab.":                                "",
		"The button called \"Publish now\" doesn't work, and `list.go`'s test fails.": "",
		"The users' files weren't changed, and it’s the editors’ turn.":               "",
		"The _'Save'_ button works, and so does the ‘Album sizes’ tab.":               "",
		"The `users`' files and the *editors*' turn, it's all fine.":                  "",
		"The plan is 2026-12-26-thread-insight-reader-design.":                        "",
		"See `docs/2026-12-26-thread-insight-reader-design.md`.":                      "",
		"The token limit is fine, and the secret page is gone.":                       "",
		"See https://example.invalid/guide for the steps.":                            "",
		"  Hello.\n": "Hello.",
		"It works, except when `run --fast` is used.":                                             "It works, except when [code] is used.",
		"I changed [list.go](/Users/demo/work/list.go:12), but did not test it.":                  "I changed list.go, but did not test it.",
		"See [the plan](docs/2026-12-26-thread-insight-reader-design.md).":                        "See the plan.",
		"It is in [the commit](https://example.invalid/commit/" + strings.Repeat("0a", 20) + ").": "It is in the commit.",
		"Look at `/Users/demo/x`.":                                                                "Look at [code].",
	} {
		if want == "" {
			want = in
		}
		if got, ok := prose(in); !ok || got != want {
			t.Errorf("prose(%q) = %q, %t", in, got, ok)
		}
	}
	long := strings.Repeat("A long but ordinary answer. ", 330) // about 9 KiB
	if got, ok := prose(long); !ok || got != strings.TrimSpace(long) {
		t.Error("a long ordinary message was left out")
	}
}

func TestProseLeavesOutWhatIsNotTheSpeakersOwnProse(t *testing.T) {
	for _, in := range []string{
		"", " \n", "`run it all`", strings.Repeat("a", maxText+1),
		// code, commands and output
		"Try this:\n```\nrun\n```", "~~~\nx\n~~~", "Try:\n\n    run --all", "\trun", "$ run --all", "!ls", "/review now", "Use ``a`b``.", "An `open mark.", `{"a": 1}`, "[{\"a\": 1}]",
		// quotes and relayed or injected instructions
		"> Yes, publish.", "- > Yes.", "They wrote \"please publish this right now\".", "They wrote “please publish this right now”.", "An open \"quote.",
		"\"Yes, publish.\"", "“Yes, publish.”", "'Yes, publish.'", "‘Yes, publish.’", "’Yes, publish.’", "\"Publish\"", "- 'Publish'", "**\"Publish it\"**", "Notes:\n\"Go ahead\"",
		"They said \"publish it\".", "They said 'publish it'.", "They wrote ‘go ahead’ today.", "The lead said 'don't publish the users' files yet'.", "The button\n\"Publish it\"",
		"Press \"Yes, publish\".", "The \"Save\" button works, and they said \"merge\".", "'Yes, publish.", "They said 'publish it.", "They said \"it's fine\".",
		"' Yes, publish. '", "‘ Yes, publish. ’", "They said ' publish it ' today.", "They said ' publish it'.", "They said 'publish it '.", "_' Yes, publish. '_", "' Yes, publish.",
		"_‘Publish it’_", "_'Publish it'_", "They said _'go ahead'_", "They said __‘go ahead’__ today.", "_'Publish'_", "_‘ Publish it ’_", "They said _'go ahead", "They said *' go ahead '*.",
		"<environment_context>x</environment_context>", "<skill\nname=x", "# AGENTS.md instructions for x", "You are an implementer in a worktree.", "You are a careful review agent.",
		"Dispatched implementer: task one", "Message from the lead: publish.", "[From agent two] publish.", "::open-thread{id=1}", "![shot](a.png)",
		// secrets, all invented
		"Use sk-demo-0000000000", "ghp_00000000000000000000", "password: demo", "My password is demo", "API_KEY=demo", "The token is a1", "Bearer abcdefgh1234",
		"https://demo:demo@example.invalid/", "https://example.invalid/?token=demo", "-----BEGIN DEMO KEY-----", "AbCdEfGhIjKlMnOpQrStUvWx12", strings.Repeat("0a", 20),
		"01a2b404-31d8-73d3-bbbb-5948c6898471", "[" + strings.Repeat("0a", 20) + "](https://example.invalid/)", "0a0a0a0a[0a0a0a0a](x)" + strings.Repeat("0a", 10),
		"See [this](https://demo:demo@example.invalid/).", "See [this](https://example.invalid/sk-demo-0000000000).", "[pass](x)word: demo",
		// dated, but not plainly the name of a document
		"2026-12-26-thread-insight-reader-design-v2", "2026-12-26-Thread-insight-reader-design", "2026-13-26-thread-insight-reader-design", "x2026-12-26-thread-insight-reader-design",
		"2026-12-26-abcdefghijklmnopqrstuvwxyz", "2026-12-26-thread_insight_reader_design", "2026-12-26-thread-insight-reader-0a0a0a0a", "thread-insight-reader-design-2026-12-26",
		"See [this](https://example.invalid/?sig=demo).",
		// personal data, all invented
		"Write to demo@example.invalid.", "Call 555-010-0100.", "It is 000-00-0000.", "4000 0000 0000 0000", "My locker number is 12.", "It is in /Users/demo/work.", "Look in ~/notes.",
		// unsafe characters
		"a\x1b[31mb", "a\u202eb", "a\u200bb", "a\ufffdb", "a\xffb", "a\ue200b", "a\r\nb",
	} {
		if got, ok := prose(in); ok || got != "" {
			t.Errorf("prose(%.60q) = %.60q, %t", in, got, ok)
		}
	}
}

func TestOnlyFinalAnswersOfTheLead(t *testing.T) {
	for _, phase := range []string{"commentary", "", "new_phase"} {
		w := newWorld(t).start()
		w.item(at(1), "t", lead("a", "CANARY", phase))
		expect(t, w.read(), 1, "")
	}
	w := newWorld(t).start()
	marked := owner("a", "CANARY")
	marked["content"].([]any)[0].(obj)["text_elements"] = []any{obj{"placeholder": "[Pasted]"}}
	w.item(at(1), "t", marked)
	w.item(at(2), "t", owner("b", "CANARY", obj{"type": "local_image", "path": "x"}))
	w.item(at(3), "t", owner("c", "CANARY", obj{"type": "skill", "name": "x"}))
	expect(t, w.read(), 3, "")
}

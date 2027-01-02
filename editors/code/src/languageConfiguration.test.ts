import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

const { indentationRules } = JSON.parse(
  readFileSync(join(__dirname, "../language-configuration.json"), "utf-8")
) as { indentationRules: { increaseIndentPattern: string; decreaseIndentPattern: string } };
const increase = new RegExp(indentationRules.increaseIndentPattern, "u");
const decrease = new RegExp(indentationRules.decreaseIndentPattern, "u");

describe("indentation after Enter", () => {
  it.each([
    "def welcome(name):",
    "def welcome(name):  # public helper",
    "def welcome(name):# no space",
    "    if ready:  # it's ready: go",
    'elif name == "#1":  # quoted hash',
    "else:  # fallback",
    "for key in {'a:b': 1}:  # quoted colon",
    "if name == 'it\\'s':  # escaped quote",
    "):  # end of a long signature",
    '    "key":',
    "    The caller's options:",
    '    """Supported keys:',
    '    """:',
  ])("indents after %s", (line) => {
    expect(increase.test(line)).toBe(true);
  });

  it.each([
    "# note:",
    "    # Example: # nested:",
    "value = 1  # note:",
    'label = "//pkg:"  # target',
    "label = '# not a comment:'",
    '    "key": 1,  # note:',
    'return {"a": 1}  # done',
    "if ready: return  # early",
  ])("keeps the indentation after %s", (line) => {
    expect(increase.test(line)).toBe(false);
  });

  it("dedents only elif and else", () => {
    expect(["    elif ready:", "    else:  # fallback"].every((l) => decrease.test(l))).toBe(true);
    expect(["    elsewhere = 1", "    # else:"].some((l) => decrease.test(l))).toBe(false);
  });
});

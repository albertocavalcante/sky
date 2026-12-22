"""A rule whose helper functions are tested without Bazel."""

GreetingInfo = provider(
    doc = "A greeting and the names it is for.",
    fields = {
        "names": "Sorted list of names.",
        "text": "The greeting.",
    },
)

def make_greeting(names, polite = False):
    """Returns the GreetingInfo for a list of names."""
    if not names:
        fail("names must not be empty")
    names = sorted(names)
    word = "Good day" if polite else "Hi"
    return GreetingInfo(names = names, text = "{}, {}!".format(word, " and ".join(names)))

def _greeting_impl(ctx):
    info = make_greeting(ctx.attr.names, ctx.attr.polite)
    out = ctx.actions.declare_file(ctx.label.name + ".txt")
    ctx.actions.write(out, info.text)
    return [DefaultInfo(files = depset([out])), info]

greeting = rule(
    implementation = _greeting_impl,
    attrs = {
        "names": attr.string_list(mandatory = True),
        "polite": attr.bool(default = False),
    },
)

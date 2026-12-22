# The shape of a host that calls main(ctx), as Skycfg does: a few modules, and a type
# that a file only sees as a parameter.
dialect(format = 1, name = "messages", files = ["*.msg"])

proto: Proto
yaml: Codec
json: Codec

class Codec:
    def encode(value, /) -> str: ...
    def decode(text: str, /) -> Any: ...

class Proto:
    """Messages from a schema."""
    def package(name: str, /) -> Package: ...
    text: Codec

class Package: ...

class Context:
    """What main gets."""
    vars: dict[str, Any]

def entry(main: Callable[[Context], list]): ...

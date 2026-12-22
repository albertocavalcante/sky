# The shape of a host whose types are also functions, as in Kurtosis: PortSpec(...)
# creates a value, and a Service only comes back from a call.
dialect(format = 1, name = "enclaves", files = ["*.enclave"], syntax = ["top_level_control"])

def PortSpec(number: int, /, protocol: str = "TCP") -> PortSpec:
    """Describe a port."""

class PortSpec:
    number: int
    protocol: str

class Service:
    """A running service, which only start returns."""
    hostname: str
    ports: dict[str, PortSpec]

def start(name: str, /, *, ports: dict[str, PortSpec] = {}) -> Service: ...

time: Time

class Time:
    def parse(self, text: str, /, format = ...) -> Moment: ...

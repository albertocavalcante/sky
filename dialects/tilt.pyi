# The names of Tilt, for Sky. See "Describe your own dialect" in the documentation.
#
# From Tilt v0.38.0 (commit 56d5c6be58a630cee75c8ab96429b280e3b00aa4):
#   names       every AddBuiltin and AddValue call in internal/tiltfile
#   signatures  what each function in internal/tiltfile reads, mostly by UnpackArgs;
#               https://docs.tilt.dev/api.html differs in places
#   syntax      internal/tiltfile/starkit/environment.go, lines 19 to 25
# The descriptions are our own.

dialect(
    format = 1,
    name = "tilt",
    extends = "starlark",
    files = ["Tiltfile", "*.tiltfile", "*.tilt"],
    syntax = ["set", "while", "top_level_control", "global_reassign", "recursion"],
)

__file__: str
"""The path of the file that runs."""

__name__: str
"""\"__main__\" in the Tiltfile that Tilt starts with, and the name of the file in others."""

TRIGGER_MODE_AUTO: TriggerMode
"""Update a resource when its files change."""

TRIGGER_MODE_MANUAL: TriggerMode
"""Update a resource only when asked to."""

def allow_k8s_contexts(contexts: str | list[str]):
    """Allow Tilt to deploy to these Kubernetes contexts."""

def analytics_settings(enable: bool):
    """Turn usage reports on or off."""

def blob(input: str) -> Blob:
    """Wrap a string, for functions that take a path or a blob."""

def ci_settings(k8s_grace_period: str = "", timeout: str = "30m", readiness_timeout: str = "5m"):
    """Configure tilt ci."""

def custom_build(
    ref: str,
    command: str | list[str],
    deps: list[str],
    tag: str = "",
    disable_push: bool = False,
    skips_local_docker: bool = False,
    live_update: list[LiveUpdateStep] = [],
    match_in_env_vars: bool = False,
    ignore: str | list[str] = [],
    entrypoint: str | list[str] = [],
    container_args: list[str] = None,
    command_bat_val: str = "",
    outputs_image_ref_to: str = "",
    command_bat: str | list[str] = "",
    image_deps: list[str] = [],
    env: dict[str, str] = {},
    dir: str = "",
):
    """Build a container image with your own command."""

def dc_resource(
    name: str,
    image: str = "",
    trigger_mode: TriggerMode = TRIGGER_MODE_AUTO,
    resource_deps: list[str] = [],
    infer_links: bool = True,
    links: str | Link | list[str | Link] = [],
    labels: str | list[str] = [],
    auto_init: bool = True,
    project_name: str = "",
    new_name: str = "",
):
    """Configure a Docker Compose service."""

def decode_json(json: str | Blob) -> StructuredDataType:
    """Parse a JSON string."""

def decode_yaml(yaml: str | Blob) -> StructuredDataType:
    """Parse a YAML string."""

def decode_yaml_stream(yaml: str | Blob) -> list[StructuredDataType]:
    """Parse a YAML string with several documents."""

def default_registry(host: str, host_from_cluster: str = None, single_name: str = ""):
    """Push all images to this registry."""

def disable_snapshots():
    """Turn off snapshots in the UI."""

def docker_build(
    ref: str,
    context: str,
    build_args: dict[str, str] = {},
    dockerfile: str = "Dockerfile",
    dockerfile_contents: str | Blob = "",
    cache: str | list[str] = [],  # obsolete: Tilt warns and ignores it
    live_update: list[LiveUpdateStep] = [],
    match_in_env_vars: bool = False,
    ignore: str | list[str] = [],
    only: str | list[str] = [],
    entrypoint: str | list[str] = [],
    container_args: list[str] = None,
    target: str = "",
    ssh: str | list[str] = "",
    secret: str | list[str] = "",
    network: str = "",
    extra_tag: str | list[str] = "",
    cache_from: str | list[str] = [],
    pull: bool = False,
    platform: str = "",
    extra_hosts: str | list[str] = [],
):
    """Build a container image from a Dockerfile."""

def docker_compose(
    configPaths: str | Blob | list[str | Blob],
    env_file: str = None,
    project_name: str = "",
    profiles: str | list[str] = [],
    wait=False,
):
    """Run the services of a Docker Compose file."""

def docker_prune_settings(
    disable: bool = False,
    max_age_mins: int = 360,
    num_builds: int = 0,
    interval_hrs: int = 1,
    keep_recent: int = 2,
):
    """Configure how Tilt removes old images."""

def enable_feature(msg: str):
    """Turn a feature flag on."""

def encode_json(obj: StructuredDataType) -> Blob:
    """Write a value as JSON."""

def encode_yaml(obj: StructuredDataType) -> Blob:
    """Write a value as YAML."""

def encode_yaml_stream(objs: list[StructuredDataType]) -> Blob:
    """Write several values as YAML documents."""

def exec_action(command: list[str]) -> ExecAction:
    """Probe with a command."""

def exit(code: Any = None):
    """Stop without an error."""

def fail(msg: str):
    """Stop with an error."""

def fall_back_on(paths: str | list[str]) -> LiveUpdateStep:
    """Rebuild the whole image when one of these files changes."""

def filter_yaml(
    yaml: str | list[str] | Blob,
    labels: dict = None,
    name: str = None,
    namespace: str = None,
    kind: str = None,
    api_version: str = None,
):
    """Split YAML into the objects that match and the rest."""

def helm(
    paths: str,
    name: str = "",
    namespace: str = "",
    values: str | list[str] = [],
    set: str | list[str] = [],
    kube_version: str = "",
    skip_crds: bool = False,
) -> Blob:
    """Render a Helm chart and return the YAML."""

def http_get_action(
    port: int,
    host: str = "localhost",
    scheme: str = "http",
    path: str = "",
) -> HTTPGetAction:
    """Probe with an HTTP request."""

def include(path: str):
    """Run another Tiltfile."""

def initial_sync() -> LiveUpdateStep:
    """Sync all files when the container starts."""

def k8s_context() -> str:
    """Return the name of the current Kubernetes context."""

def k8s_custom_deploy(
    name: str,
    apply_cmd: str | list[str],
    delete_cmd: str | list[str],
    deps: str | list[str],
    image_selector: str = "",
    live_update: list[LiveUpdateStep] = [],
    apply_dir: str = "",
    apply_env: dict[str, str] = {},
    apply_cmd_bat: str | list[str] = "",
    delete_dir: str = "",
    delete_env: dict[str, str] = {},
    delete_cmd_bat: str | list[str] = "",
    container_selector: str = "",
    image_deps: list[str] = [],
):
    """Deploy to Kubernetes with your own commands."""

def k8s_kind(
    kind: str,
    *,
    image_json_path: str | list[str] = [],
    api_version: str = None,
    image_object: dict = None,
    pod_readiness: str = "",
):
    """Describe a custom kind of Kubernetes object, such as where it names images."""

def k8s_namespace() -> str:
    """Return the name of the current Kubernetes namespace."""

def k8s_resource(
    workload: str = "",
    new_name: str = "",
    port_forwards: str | int | PortForward | list[str | int | PortForward] = [],
    extra_pod_selectors: dict[str, str] | list[dict[str, str]] = [],
    trigger_mode: TriggerMode = TRIGGER_MODE_AUTO,
    resource_deps: list[str] = [],
    objects: list[str] = [],
    auto_init: bool = True,
    pod_readiness: str = "",
    links: str | Link | list[str | Link] = [],
    labels: str | list[str] = [],
    discovery_strategy: str = "",
):
    """Configure a Kubernetes resource, or create one from objects."""

def k8s_yaml(yaml: str | list[str] | Blob, allow_duplicates: bool = False):
    """Deploy the Kubernetes objects of a YAML file or blob."""

def kustomize(paths: str, kustomize_bin: str = None, flags: list[str] = []) -> Blob:
    """Run kustomize on a directory and return the YAML."""

def link(url: str, name: str = "") -> Link:
    """Describe a link that the UI shows for a resource."""

def listdir(dir: str, recursive: bool = False) -> list[str]:
    """List the files of a directory."""

def load_dynamic(path: str) -> dict[str, Any]:
    """Run another Tiltfile and return its global names."""

def local(
    command: str | list[str],
    quiet: bool = False,
    command_bat: str | list[str] = "",
    echo_off: bool = False,
    env: dict[str, str] = {},
    dir: str = "",
    stdin: str | Blob | None = None,
) -> Blob:
    """Run a command on the host and return its output."""

def local_resource(
    name: str,
    cmd: str | list[str] = "",
    deps: str | list[str] = None,
    trigger_mode: TriggerMode = TRIGGER_MODE_AUTO,
    resource_deps: list[str] = [],
    ignore: str | list[str] = [],
    auto_init: bool = True,
    serve_cmd: str | list[str] = "",
    cmd_bat: str | list[str] = "",
    serve_cmd_bat: str | list[str] = "",
    allow_parallel: bool = False,
    links: str | Link | list[str | Link] = [],
    labels: list[str] = [],
    env: dict[str, str] = {},
    serve_env: dict[str, str] = {},
    readiness_probe: Probe = None,
    dir: str = "",
    serve_dir: str = "",
):
    """Run a command or a server on the host as a resource. Needs cmd, serve_cmd or both."""

def port_forward(
    local_port: int,
    container_port: int | None = None,
    name: str | None = None,
    link_path: str | None = None,
    host: str | None = None,
) -> PortForward:
    """Describe a port forward for a Kubernetes resource."""

def probe(
    initial_delay_secs: int = 0,
    timeout_secs: int = 1,
    period_secs: int = 10,
    success_threshold: int = 1,
    failure_threshold: int = 3,
    exec: ExecAction | None = None,
    http_get: HTTPGetAction | None = None,
    tcp_socket: TCPSocketAction | None = None,
) -> Probe:
    """Describe a check of whether a local resource is ready."""

def read_file(paths: str, default: str = None) -> Blob:
    """Read a file, and run the Tiltfile again when it changes."""

def read_json(paths: str, default: str = None) -> StructuredDataType:
    """Read and parse a JSON file."""

def read_yaml(paths: str, default: StructuredDataType = None) -> StructuredDataType:
    """Read and parse a YAML file."""

def read_yaml_stream(
    paths: str,
    default: list[StructuredDataType] = None,
) -> list[StructuredDataType]:
    """Read and parse a YAML file with several documents."""

def restart_container() -> LiveUpdateStep:
    """Restart the container after an update. For Docker Compose only."""

def run(
    cmd: str | list[str],
    trigger: list[str] | str = [],
    echo_off: bool = False,
) -> LiveUpdateStep:
    """Run a command in the container after files are synced."""

def secret_settings(disable_scrub: bool):
    """Configure how secrets are hidden in logs."""

def set_team(team_id: str):
    """Connect the project to a Tilt team."""

def struct(**kwargs) -> Any:
    """Create a value with these fields."""

def sync(local_path: str, remote_path: str) -> LiveUpdateStep:
    """Copy changed files into the running container."""

def tcp_socket_action(port: int, host: str = "localhost") -> TCPSocketAction:
    """Probe with a TCP connection."""

def trigger_mode(trigger_mode: TriggerMode):
    """Set whether resources update on file changes or by hand."""

def update_settings(
    max_parallel_updates: int = 3,
    k8s_upsert_timeout_secs: int = 30,
    suppress_unused_image_warnings: str | list[str] = None,
    k8s_server_side_apply: str = "auto",
):
    """Configure how resources are updated, such as how many at a time."""

def version_settings(check_updates: bool = True, constraint: str = ""):
    """Configure update checks and the Tilt versions that may run the file."""

def warn(msg: str):
    """Print a warning."""

def watch_file(paths: str):
    """Run the Tiltfile again when the file changes."""

def watch_settings(ignore: str | list[str] = []):
    """Ignore files in all watches."""

def workload_to_resource_function(func: Callable[[K8sObjectID], str]):
    """Set the function that names resources after their workloads."""

def test(
    name: str,
    cmd: str | list[str] = "",
    deps: str | list[str] = None,
    trigger_mode: TriggerMode = TRIGGER_MODE_AUTO,
    resource_deps: list[str] = [],
    ignore: str | list[str] = [],
    auto_init: bool = True,
    serve_cmd: str | list[str] = "",
    cmd_bat: str | list[str] = "",
    serve_cmd_bat: str | list[str] = "",
    allow_parallel: bool = False,
    links: str | Link | list[str | Link] = [],
    labels: list[str] = [],
    env: dict[str, str] = {},
    serve_env: dict[str, str] = {},
    readiness_probe: Probe = None,
    dir: str = "",
    serve_dir: str = "",
):
    """Old name for a local_resource that runs tests."""

def disable_feature(msg: str):
    """Turn a feature flag off."""

def module(name: str, /, **kwargs):
    """Create a module value with these fields."""

def k8s_image_json_path(
    paths: str | list[str],
    api_version: str = "",
    kind: str = "",
    name: str = "",
    namespace: str = "",
):
    """Old way to say where a custom kind names its images. Use k8s_kind."""

def local_git_repo(paths: str):
    """Describe a git checkout. Kept for old files."""

def experimental_analytics_report(tags: dict[str, str]):
    """Add tags to the usage reports."""

def experimental_metrics_settings(*args, **kwargs):
    """Kept for old files."""

def experimental_telemetry_cmd(
    cmd: str | list[str],
    cmd_bat: str | list[str] = "",
    period: str = "",
    dir: str = "",
):
    """Send telemetry to a command."""

config: Config

class Config:
    """Settings that the user of the Tiltfile can set."""

    tilt_subcommand: str
    """The command that runs, such as \"up\" or \"ci\"."""

    main_path: str
    """The path of the Tiltfile that Tilt starts with."""

    main_dir: str
    """The directory of that file."""

    def define_string_list(name: str, args: bool = False, usage: str = ""):
        """Define a setting that holds strings."""

    def define_string(name: str, args: bool = False, usage: str = ""):
        """Define a setting that holds a string."""

    def define_bool(name: str, args: bool = False, usage: str = ""):
        """Define a setting that is on or off."""

    def parse() -> dict[str, Any]:
        """Return the values of the settings."""

    def set_enabled_resources(resources: list[str]):
        """Run only these resources."""

    def clear_enabled_resources():
        """Run no resource until asked to."""

    def define_object(name: str, args: bool = False, usage: str = ""):
        """Define a setting that holds a JSON value."""

os: Os

class Os:
    """The environment and the file system of the host."""

    name: str
    """\"nt\" on Windows and \"posix\" elsewhere."""

    environ: dict[str, str]
    """The environment variables."""

    def getcwd() -> str:
        """Return the current directory."""

    def getenv(key: str, default=None) -> str:
        """Return an environment variable, or the default."""

    def putenv(key: str, value: str):
        """Set an environment variable for later commands."""

    def unsetenv(key: str):
        """Remove an environment variable."""

    path: OsPath
    """Work with file names."""

shlex: Shlex

class Shlex:
    """Quote text for a shell."""

    def quote(name: str) -> str:
        """Quote a string as one word for a shell."""

sys: Sys

class Sys:
    """The Tilt process."""

    argv: list[str]
    """The arguments of the command."""

    executable: str
    """The path of the tilt program."""

v1alpha1: V1alpha1

class V1alpha1:
    """Objects of the Tilt API. This API may change."""

    def cmd(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        args: list[str] = None,
        dir: str = "",
        env: list[str] = None,
        readiness_probe: Probe | None = None,
        restart_on: RestartOnSpec | None = None,
        start_on: StartOnSpec | None = None,
        disable_source: DisableSource | None = None,
    ):
        """Run a command on the host."""

    def config_map(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        data: dict[str, str] = None,
    ):
        """Store text for other objects."""

    def extension(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        repo_name: str = "",
        repo_path: str = "",
        args: list[str] = None,
    ):
        """Install an extension."""

    def extension_repo(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        url: str = "",
        ref: str = "",
        load_host: str = "",
        git_subpath: str = "",
    ):
        """Name a place that has extensions."""

    def file_watch(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        watched_paths: list[str] = None,
        ignores: list[IgnoreDef] = None,
        disable_source: DisableSource | None = None,
    ):
        """Watch files."""

    def kubernetes_apply(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        yaml: str = "",
        image_maps: list[str] = None,
        image_locators: list[KubernetesImageLocator] = None,
        timeout: str = "",
        kubernetes_discovery_template_spec: KubernetesDiscoveryTemplateSpec | None = None,
        port_forward_template_spec: PortForwardTemplateSpec | None = None,
        pod_log_stream_template_spec: PodLogStreamTemplateSpec | None = None,
        discovery_strategy: str = "",
        disable_source: DisableSource | None = None,
        apply_cmd: KubernetesApplyCmd | None = None,
        restart_on: RestartOnSpec | None = None,
        delete_cmd: KubernetesApplyCmd | None = None,
        cluster: str = "",
        server_side_apply: bool = False,
    ):
        """Deploy YAML to a cluster."""

    def kubernetes_discovery(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        watches: list[KubernetesWatchRef] = None,
        extra_selectors: list[LabelSelector] = None,
        port_forward_template_spec: PortForwardTemplateSpec | None = None,
        pod_log_stream_template_spec: PodLogStreamTemplateSpec | None = None,
        cluster: str = "",
    ):
        """Watch the pods of a resource."""

    def ui_button(
        name: str,
        labels: dict[str, str] = None,
        annotations: dict[str, str] = None,
        location: UIComponentLocation = None,
        text: str = "",
        icon_name: str = "",
        icon_svg: str = "",
        disabled: bool = False,
        requires_confirmation: bool = False,
        inputs: list[UIInputSpec] = None,
    ):
        """Add a button to the UI."""

    def config_map_disable_source(name: str = "", key: str = "") -> ConfigMapDisableSource:
        """Turn an object off with a key of a config map."""

    def disable_source(
        config_map: ConfigMapDisableSource | None = None,
        every_config_map: list[ConfigMapDisableSource] = None,
    ) -> DisableSource:
        """Say what turns an object off."""

    def exec_action(command: list[str] = None) -> ExecAction:
        """Probe with a command."""

    def forward(
        local_port: int = 0,
        container_port: int = 0,
        host: str = "",
        name: str = "",
        path: str = "",
    ) -> Forward:
        """Describe one port forward."""

    def http_get_action(
        path: str = "",
        port: int = 0,
        host: str = "",
        scheme: str = "",
        http_headers: list[HTTPHeader] = None,
    ) -> HTTPGetAction:
        """Probe with an HTTP request."""

    def http_header(name: str = "", value: str = "") -> HTTPHeader:
        """Describe a header of an HTTP request."""

    def handler(
        exec: ExecAction | None = None,
        http_get: HTTPGetAction | None = None,
        tcp_socket: TCPSocketAction | None = None,
    ) -> Handler:
        """Describe how a probe checks."""

    def ignore_def(base_path: str = "", patterns: list[str] = None) -> IgnoreDef:
        """Describe files to ignore."""

    def kubernetes_apply_cmd(
        args: list[str] = None,
        dir: str = "",
        env: list[str] = None,
    ) -> KubernetesApplyCmd:
        """Describe a command that deploys."""

    def kubernetes_discovery_template_spec(
        extra_selectors: list[LabelSelector] = None,
    ) -> KubernetesDiscoveryTemplateSpec:
        """Describe which pods to watch."""

    def kubernetes_image_locator(
        object_selector: ObjectSelector = None,
        path: str = "",
        object: KubernetesImageObjectDescriptor | None = None,
    ) -> KubernetesImageLocator:
        """Say where an object names an image."""

    def kubernetes_image_object_descriptor(
        repo_field: str = "",
        tag_field: str = "",
    ) -> KubernetesImageObjectDescriptor:
        """Name the fields of an image in an object."""

    def kubernetes_watch_ref(
        uid: str = "",
        namespace: str = "",
        name: str = "",
    ) -> KubernetesWatchRef:
        """Name an object to watch."""

    def label_selector(
        match_labels: dict[str, str] = None,
        match_expressions: list[LabelSelectorRequirement] = None,
    ) -> LabelSelector:
        """Select objects by their labels."""

    def label_selector_requirement(
        key: str = "",
        operator: str = "",
        values: list[str] = None,
    ) -> LabelSelectorRequirement:
        """Describe one condition on a label."""

    def object_selector(
        api_version_regexp: str = "",
        kind_regexp: str = "",
        name_regexp: str = "",
        namespace_regexp: str = "",
    ) -> ObjectSelector:
        """Select objects by name, kind or namespace."""

    def pod_log_stream_template_spec(
        since_time: str = None,  # Tilt takes the name and then rejects a value
        only_containers: list[str] = None,
        ignore_containers: list[str] = None,
    ) -> PodLogStreamTemplateSpec:
        """Describe which pod logs to read."""

    def port_forward_template_spec(forwards: list[Forward] = None) -> PortForwardTemplateSpec:
        """Describe the port forwards of a resource."""

    def probe(
        handler: Handler = None,  # Tilt takes the name and then rejects a value
        initial_delay_seconds: int = 0,
        timeout_seconds: int = 0,
        period_seconds: int = 0,
        success_threshold: int = 0,
        failure_threshold: int = 0,
    ) -> Probe:
        """Describe a check of whether something is ready."""

    def restart_on_spec(
        file_watches: list[str] = None,
        ui_buttons: list[str] = None,
    ) -> RestartOnSpec:
        """Say what restarts an object."""

    def start_on_spec(
        start_after: str = None,  # Tilt takes the name and then rejects a value
        ui_buttons: list[str] = None,
    ) -> StartOnSpec:
        """Say what starts an object."""

    def tcp_socket_action(port: int = 0, host: str = "") -> TCPSocketAction:
        """Probe with a TCP connection."""

    def ui_bool_input_spec(
        default_value: bool = False,
        true_string: str | None = None,
        false_string: str | None = None,
    ) -> UIBoolInputSpec:
        """Describe a check box."""

    def ui_component_location(
        component_id: str = "",
        component_type: str = "",
    ) -> UIComponentLocation:
        """Say where a button goes."""

    def ui_hidden_input_spec(value: str = "") -> UIHiddenInputSpec:
        """Describe a value that the user does not see."""

    def ui_input_spec(
        name: str = "",
        label: str = "",
        text: UITextInputSpec | None = None,
        bool: UIBoolInputSpec | None = None,
        hidden: UIHiddenInputSpec | None = None,
        choice: UIChoiceInputSpec | None = None,
    ) -> UIInputSpec:
        """Describe an input of a button."""

    def ui_text_input_spec(default_value: str = "", placeholder: str = "") -> UITextInputSpec:
        """Describe a text field."""

    def ui_choice_input_spec(choices: list[str] = ...) -> UIChoiceInputSpec:
        """Describe a list to choose from."""

class OsPath:
    """Work with file names."""

    def abspath(path: str) -> str:
        """Return an absolute path."""

    def relpath(targpath: str, basepath: str = "") -> str:
        """Return the path relative to another one."""

    def basename(path: str) -> str:
        """Return the last part of a path."""

    def dirname(path: str) -> str:
        """Return the path without its last part."""

    def exists(path: str) -> bool:
        """Tell whether a file or directory exists."""

    def join(*paths: str) -> str:
        """Join parts of a path."""

    def realpath(path: str) -> str:
        """Return the path without symbolic links."""

class TriggerMode:
    """When Tilt updates a resource."""

    ...

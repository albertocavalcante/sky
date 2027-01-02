# The names of lucicfg, for Sky. See "Describe your own dialect" in the documentation.
#
# From lucicfg 1.47.0, luci-go commit 257a393fd33273741cd4dc182ebf0ab4635ffaea (2026-12-30):
#   names, signatures  lucicfg/starlark/stdlib, from builtins.star and the *_doc.star files
#   exec, syntax       starlark/interpreter/interpreter.go
#   fail, json, proto  the Go code, because the *_doc.star files differ from it
#   format_style       lucicfg fmt
# The descriptions are our own. PACKAGE.star has other names: see lucicfg-package.pyi.

dialect(
    format = 1,
    name = "lucicfg",
    extends = "starlark",
    files = ["*.star"],
    implementation = "go",
    syntax = ["set"],
    root_files = ["PACKAGE.star"],
    load_functions = ["exec"],
    format_style = "lucicfg",
)

def exec(module):
    """Run another module and return its global names."""

def fail(*args, sep = " ", trace = None):
    """Stop with an error message, and with the stack trace of another place if it is given."""

def stacktrace(skip = None):
    """Return the current stack trace."""

def struct(**kwargs):
    """Create a value with these fields."""

def to_json(value, /) -> str:
    """Turn a value into JSON. New code uses json.encode."""

acl: Acl

class Acl:
    """Roles of the older access lists. New projects use luci.binding."""

    def entry(roles, *, groups = None, users = None, projects = None):
        """Give roles to groups, users or projects."""

    PROJECT_CONFIGS_READER: Any
    """Can read the configuration of the project."""

    LOGDOG_READER: Any
    """The role reader of LogDog."""

    LOGDOG_WRITER: Any
    """The role writer of LogDog."""

    BUILDBUCKET_READER: Any
    """The role reader of Buildbucket."""

    BUILDBUCKET_LIMITED_TRIGGERER: Any
    """The role triggerer (limited) of Buildbucket."""

    BUILDBUCKET_TRIGGERER: Any
    """The role triggerer of Buildbucket."""

    BUILDBUCKET_OWNER: Any
    """The role owner of Buildbucket."""

    SCHEDULER_READER: Any
    """The role reader of the scheduler."""

    SCHEDULER_LIMITED_TRIGGERER: Any
    """The role triggerer (limited) of the scheduler."""

    SCHEDULER_TRIGGERER: Any
    """The role triggerer of the scheduler."""

    SCHEDULER_OPERATOR: Any
    """The role operator of the scheduler."""

    SCHEDULER_OWNER: Any
    """The role owner of the scheduler."""

    CQ_COMMITTER: Any
    """Can submit changes with CQ."""

    CQ_DRY_RUNNER: Any
    """Can start a dry run of CQ."""

    CQ_NEW_PATCHSET_RUN_TRIGGERER: Any
    """CQ starts a run for each new patch set."""

buildbucket: Buildbucket

class Buildbucket:
    """Helpers for Buildbucket."""

    def custom_metric(name, predicates, extra_fields = None):
        """Define a metric for builds or builders."""

    def validate_custom_metrics(attr, custom_metrics):
        """Check a list of metrics in a rule of your own."""

cq: Cq

class Cq:
    """Helpers for CQ, which tests and submits changes."""

    def refset(repo = None, *, refs = None, refs_exclude = None):
        """Choose refs of a Gerrit repository for a CQ group to watch."""

    def retry_config(
        *,
        single_quota = None,
        global_quota = None,
        failure_weight = None,
        transient_failure_weight = None,
        timeout_weight = None,
    ):
        """Say how often a CQ group retries failed builds."""

    def run_mode(
        name = None,
        cq_label_value = None,
        triggering_label = None,
        triggering_value = None,
    ):
        """Define a run mode and the Gerrit labels that start it."""

    def location_filter(
        gerrit_host_regexp = None,
        gerrit_project_regexp = None,
        gerrit_ref_regexp = None,
        path_regexp = None,
        exclude = False,
    ):
        """Choose changed files by host, project, ref and path."""

    def post_action_triggering_condition(mode = None, statuses = None):
        """Say after which runs a post action happens."""

    def post_action_gerrit_label_votes(name = None, labels = None, conditions = None):
        """Vote on Gerrit labels after a run."""

    def tryjob_experiment(*, name = None, owner_group_allowlist = None):
        """Enable an experiment for tryjobs."""

    def user_limit(name = None, users = None, groups = None, run = None, overrides = None):
        """Limit the runs of some users and groups."""

    def user_limit_schedule(timezone = None, days = None, start_time = None, duration = None):
        """Choose a time of the week for another limit."""

    def user_limit_override(schedule = None, run = None):
        """Use another limit at scheduled times."""

    def run_limits(max_active = None, reach_limit_msg = None):
        """Limit how many runs a user has at once."""

    ACTION_NONE: Any
    """No access to CQ."""

    ACTION_DRY_RUN: Any
    """Can start a dry run."""

    ACTION_COMMIT: Any
    """Can submit."""

    RETRY_NONE: Any
    """Retry nothing."""

    RETRY_TRANSIENT_FAILURES: Any
    """Retry only infrastructure failures."""

    RETRY_ALL_FAILURES: Any
    """Retry all failures."""

    COMMENT_LEVEL_UNSET: Any
    """The default amount of detail in comments."""

    COMMENT_LEVEL_FULL: Any
    """Comments name all builders."""

    COMMENT_LEVEL_RESTRICTED: Any
    """Comments leave out builders that users cannot see."""

    MODE_DRY_RUN: str
    """Test a change without submitting it."""

    MODE_FULL_RUN: str
    """Test and submit a change."""

    MODE_NEW_PATCHSET_RUN: str
    """Test each new patch set."""

    GERRIT_LISTENER_TYPE_PUBSUB: Any
    """Learn about changes from Pub/Sub."""

    GERRIT_LISTENER_TYPE_LEGACY_POLLER: Any
    """Ask Gerrit for changes from time to time."""

    STATUS_CANCELLED: Any
    """The run was cancelled."""

    STATUS_FAILED: Any
    """The run failed."""

    STATUS_SUCCEEDED: Any
    """The run succeeded."""

io: Io

class Io:
    """Read files of the package."""

    def read_file(path) -> str:
        """Return the text of a file."""

    def read_proto(ctor, path, encoding = None):
        """Read a protobuf message from a file."""

json: Json

class Json:
    """Read and write JSON."""

    def encode(x, /) -> str:
        """Turn a value into JSON without blanks."""

    def encode_indent(x, /, *, prefix = "", indent = "\t") -> str:
        """Turn a value into JSON on several lines."""

    def decode(x, /, default = ...):
        """Read a value from JSON."""

    def indent(str, /, *, prefix = "", indent = "\t") -> str:
        """Put JSON on several lines."""

luci: Luci

class Luci:
    """The rules that describe a LUCI project."""

    def project(
        *,
        name = None,
        config_dir = None,
        dev = False,
        buildbucket = None,
        logdog = None,
        milo = None,
        notify = None,
        scheduler = None,
        swarming = None,
        change_verifier = None,
        tricium = None,
        acls = None,
        bindings = None,
        enforce_realms_in = None,
        omit_lucicfg_metadata = False,
    ):
        """Define the project. Call it once, before other rules."""

    def realm(*, name, extends = None, bindings = None, enforce_in = None):
        """Define a realm."""

    def binding(
        *,
        realm = None,
        roles = None,
        groups = None,
        users = None,
        projects = None,
        conditions = None,
    ):
        """Give roles in a realm to groups, users or projects."""

    def restrict_attribute(attribute, values):
        """Limit a binding to some values of an attribute."""

    def custom_role(*, name, extends = None, permissions = None):
        """Define a role from permissions and other roles."""

    def logdog(*, gs_bucket = None, cloud_logging_project = None):
        """Configure LogDog for the project."""

    def bucket(
        *,
        name = None,
        acls = None,
        extends = None,
        bindings = None,
        shadows = None,
        constraints = None,
        dynamic = False,
    ):
        """Define a bucket, which holds builders."""

    def executable(
        name = None,
        cipd_package = None,
        cipd_version = None,
        cmd = None,
        wrapper = None,
    ):
        """Define the program that a builder runs."""

    def recipe(
        *,
        name = None,
        cipd_package = None,
        cipd_version = None,
        recipe = None,
        use_bbagent = None,
        use_python3 = None,
        wrapper = None,
    ):
        """Define a recipe that a builder runs."""

    def builder(
        *,
        name = None,
        bucket = None,
        description_html = None,
        executable = None,
        properties = None,
        allowed_property_overrides = None,
        service_account = None,
        caches = None,
        execution_timeout = None,
        grace_period = None,
        heartbeat_timeout = None,
        max_concurrent_builds = None,
        dimensions = None,
        priority = None,
        swarming_host = None,
        swarming_tags = None,
        expiration_timeout = None,
        wait_for_capacity = None,
        retriable = None,
        schedule = None,
        triggering_policy = None,
        build_numbers = None,
        experimental = None,
        experiments = None,
        task_template_canary_percentage = None,
        repo = None,
        resultdb_settings = None,
        test_presentation = None,
        backend = None,
        backend_alt = None,
        shadow_service_account = None,
        shadow_pool = None,
        shadow_properties = None,
        shadow_dimensions = None,
        triggers = None,
        triggered_by = None,
        notifies = None,
        contact_team_email = None,
        custom_metrics = None,
    ):
        """Define a builder."""

    def gitiles_poller(
        *,
        name = None,
        bucket = None,
        repo = None,
        refs = None,
        path_regexps = None,
        path_regexps_exclude = None,
        schedule = None,
        triggers = None,
    ):
        """Start builders when a Git ref changes."""

    def milo(*, logo = None, favicon = None, bug_url_template = None):
        """Configure Milo, the web interface, for the project."""

    def list_view(*, name = None, title = None, favicon = None, entries = None):
        """Show builders in a list."""

    def list_view_entry(builder = None, *, list_view = None):
        """Add a builder to a list view."""

    def console_view(
        *,
        name = None,
        title = None,
        repo = None,
        refs = None,
        exclude_ref = None,
        include_experimental_builds = None,
        header = None,
        favicon = None,
        default_commit_limit = None,
        default_expand = None,
        entries = None,
    ):
        """Show builders in a table with one row per commit."""

    def console_view_entry(
        builder = None,
        *,
        short_name = None,
        category = None,
        console_view = None,
    ):
        """Add a builder to a console view."""

    def external_console_view(*, name = None, title = None, source = None):
        """Show a console of another project."""

    def notify(*, tree_closing_enabled = False):
        """Configure LUCI Notify for the project."""

    def notifier(
        *,
        name = None,
        on_occurrence = None,
        on_new_status = None,
        failed_step_regexp = None,
        failed_step_regexp_exclude = None,
        on_failure = None,
        on_new_failure = None,
        on_status_change = None,
        on_success = None,
        notify_emails = None,
        notify_rotation_urls = None,
        notify_blamelist = None,
        blamelist_repos_whitelist = None,
        template = None,
        notified_by = None,
    ):
        """Send messages about the results of builders."""

    def tree_closer(
        *,
        name = None,
        tree_name = None,
        tree_status_host = None,
        failed_step_regexp = None,
        failed_step_regexp_exclude = None,
        template = None,
        notified_by = None,
    ):
        """Close the tree when a builder fails."""

    def builder_health_notifier(
        owner_email,
        ignore_buckets = None,
        disable = None,
        additional_emails = None,
        notify_all_healthy = None,
        gardened_builders_only = None,
    ):
        """Send mail about unhealthy builders."""

    def notifier_template(*, name = None, body = None):
        """Define the text of a message."""

    def cq(
        *,
        submit_max_burst = None,
        submit_burst_delay = None,
        draining_start_time = None,
        status_host = None,
        honor_gerrit_linked_accounts = None,
        gerrit_listener_type = None,
    ):
        """Configure CQ for the project."""

    def cq_group(
        *,
        name = None,
        watch = None,
        acls = None,
        allow_submit_with_open_deps = None,
        allow_owner_if_submittable = None,
        trust_dry_runner_deps = None,
        allow_non_owner_dry_runner = None,
        tree_status_host = None,
        tree_status_name = None,
        retry_config = None,
        cancel_stale_tryjobs = None,
        verifiers = None,
        additional_modes = None,
        user_limits = None,
        user_limit_default = None,
        post_actions = None,
        tryjob_experiments = None,
        combine_cls_stabilization_delay = None,
    ):
        """Define which refs CQ watches and which checks run."""

    def cq_tryjob_verifier(
        builder = None,
        *,
        cq_group = None,
        includable_only = None,
        result_visibility = None,
        disable_reuse = None,
        disable_reuse_footers = None,
        reuse_max_commit_distance = None,
        reuse_max_age = None,
        cancel_stale = None,
        experiment_percentage = None,
        location_filters = None,
        owner_whitelist = None,
        equivalent_builder = None,
        equivalent_builder_percentage = None,
        equivalent_builder_whitelist = None,
        mode_allowlist = None,
    ):
        """Add a builder to the checks of a CQ group."""

    def bucket_constraints(bucket = None, pools = None, service_accounts = None):
        """Limit the pools and service accounts of a bucket."""

    def buildbucket_notification_topic(*, name, compression = 'ZLIB'):
        """Publish build updates to a Pub/Sub topic."""

    def task_backend(name = None, target = None, config = None):
        """Define the service that runs the tasks of a builder."""

    def dynamic_builder_template(
        *,
        bucket = None,
        executable = None,
        properties = None,
        allowed_property_overrides = None,
        service_account = None,
        caches = None,
        execution_timeout = None,
        grace_period = None,
        heartbeat_timeout = None,
        dimensions = None,
        priority = None,
        expiration_timeout = None,
        retriable = None,
        experiments = None,
        resultdb_settings = None,
        test_presentation = None,
        backend = None,
        backend_alt = None,
        contact_team_email = None,
        custom_metrics = None,
    ):
        """Define defaults for the builders of a dynamic bucket."""

    def cipd_prefix(prefix = None, *, realm = None, bindings = None):
        """Configure a CIPD package prefix."""

lucicfg: Lucicfg

class Lucicfg:
    """Functions of lucicfg itself."""

    def version() -> tuple[int, int, int]:
        """Return the version of lucicfg as three numbers."""

    def check_version(min, message = None):
        """Fail if lucicfg is older than this version."""

    def config(
        *,
        config_service_host = None,
        config_dir = None,
        tracked_files = None,
        fail_on_warnings = None,
        lint_checks = None,
    ):
        """Set options of lucicfg, such as the output directory."""

    def enable_experiment(experiment):
        """Enable an experimental feature of lucicfg."""

    def generator(impl):
        """Register a function that changes or adds output files."""

    def emit(*, dest = None, data = None) -> None:
        """Write data to an output file."""

    def main_package():
        """Describe the package that lucicfg runs."""

    def current_module():
        """Describe the module that runs now."""

    def var(*, default = None, validator = None, expose_as = None):
        """Declare a variable that modules and the command line can set."""

    def rule(*, impl, defaults = None):
        """Declare a rule of your own."""

proto: Proto

class Proto:
    """Read and write protobuf messages."""

    def to_textpb(msg) -> str:
        """Turn a message into text protobuf."""

    def to_jsonpb(msg, use_proto_names = None) -> str:
        """Turn a message into JSON."""

    def to_wirepb(msg) -> str:
        """Turn a message into binary protobuf."""

    def from_textpb(ctor, body, discard_unknown = None):
        """Read a message from text protobuf."""

    def from_jsonpb(ctor, body, discard_unknown = None):
        """Read a message from JSON."""

    def from_wirepb(ctor, body, discard_unknown = None):
        """Read a message from binary protobuf."""

    def struct_to_textpb(struct) -> str:
        """Turn a struct into text protobuf."""

    def clone(msg):
        """Copy a message with all its fields."""

    def message_type(msg):
        """Return the type of a message."""

    def new_descriptor_set(name = None, blob = None, deps = None):
        """Describe messages by a compiled descriptor set."""

    def new_loader(*descriptor_sets):
        """Create a loader for descriptor sets."""

    def default_loader():
        """Return the loader that load("@proto//...") uses."""

    def has(msg, field) -> bool:
        """Report whether a message has a field."""

resultdb: Resultdb

class Resultdb:
    """Helpers for ResultDB, which stores test results."""

    def settings(*, enable = False, bq_exports = None, history_options = None):
        """Configure ResultDB for a builder."""

    def export_test_results(*, bq_table = None, predicate = None):
        """Export test results to a BigQuery table."""

    def test_result_predicate(
        *,
        test_id_regexp = None,
        variant = None,
        variant_contains = False,
        unexpected_only = False,
    ):
        """Choose test results."""

    def validate_settings(attr, settings):
        """Check ResultDB settings in a rule of your own."""

    def history_options(*, by_timestamp = False):
        """Choose how the history of tests is indexed."""

    def export_text_artifacts(*, bq_table = None, predicate = None):
        """Export text artifacts to a BigQuery table."""

    def artifact_predicate(
        *,
        test_result_predicate = None,
        included_invocations = None,
        test_results = None,
        content_type_regexp = None,
        artifact_id_regexp = None,
    ):
        """Choose artifacts."""

    def test_presentation(*, column_keys = None, grouping_keys = None):
        """Choose how the web interface shows tests."""

    def validate_test_presentation(attr, config, required = False):
        """Check a test presentation in a rule of your own."""

scheduler: Scheduler

class Scheduler:
    """Helpers for the LUCI scheduler."""

    GREEDY_BATCHING_KIND: Any
    """The kind greedy batching, for scheduler.policy."""

    LOGARITHMIC_BATCHING_KIND: Any
    """The kind logarithmic batching, for scheduler.policy."""

    NEWEST_FIRST_KIND: Any
    """The kind newest first, for scheduler.policy."""

    def policy(
        *,
        kind,
        max_concurrent_invocations = None,
        max_batch_size = None,
        log_base = None,
        pending_timeout = None,
    ):
        """Say how the scheduler groups triggers."""

    def greedy_batching(*, max_concurrent_invocations = None, max_batch_size = None):
        """Put all waiting triggers into one build."""

    def logarithmic_batching(*, log_base, max_concurrent_invocations = None, max_batch_size = None):
        """Put a logarithmic number of waiting triggers into one build."""

    def newest_first(*, max_concurrent_invocations = None, pending_timeout = None):
        """Build the newest trigger first."""

swarming: Swarming

class Swarming:
    """Helpers for Swarming, which runs tasks on machines."""

    def cache(path, *, name = None, wait_for_warm_cache = None):
        """Keep a directory on the machine between builds."""

    def dimension(value, *, expiration = None):
        """Choose machines by a value, which can expire."""

    def validate_caches(attr, caches):
        """Check a list of caches in a rule of your own."""

    def validate_dimensions(attr, dimensions, *, allow_none = False):
        """Check dimensions in a rule of your own."""

    def validate_tags(attr, tags):
        """Check a list of tags in a rule of your own."""

time: Time

class Time:
    """Durations and dates."""

    def duration(milliseconds):
        """Return a duration of some milliseconds."""

    def epoch(layout, value, location) -> int:
        """Return the Unix time of a date as text."""

    def truncate(duration, precision):
        """Round a duration down."""

    short_date: str
    """The layout 2006-01-02 15:04:05, for time.epoch."""

    zero: Any
    """A duration of zero."""

    millisecond: Any
    """One millisecond."""

    second: Any
    """One second."""

    minute: Any
    """One minute."""

    hour: Any
    """One hour."""

    day: Any
    """One day."""

    week: Any
    """One week."""

    def days_of_week(spec) -> list[int]:
        """Turn text such as Tue,Fri-Sun into numbers."""

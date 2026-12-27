# The names of Copybara, for Sky. See "Describe your own dialect" in the documentation.
#
# From Copybara commit 3245bfbcfd3437def163635883a85f4fb865f971 (2026-12-21):
#   names       the modules that ModuleSupplier.java registers and their
#               @StarlarkMethod names, CoreGlobal.java, and SkylarkParser.java for visibility
#   signatures  https://github.com/google/copybara/blob/master/docs/reference.md
#   syntax      SkylarkParser.java, lines 220 to 227
# The descriptions are our own. "..." as a default means that the reference has no
# simple value for it.

dialect(
    format = 1,
    name = "copybara",
    extends = "starlark",
    files = ["copy.bara.sky", "*.bara.sky"],
    implementation = "java",
    load_suffix = ".bara.sky",
    syntax = ["global_reassign", "load_binds_globally"],
)

def glob(include: list[str], exclude: list[str] = []) -> glob:
    """Select files by patterns."""

def new_author(author_string: str) -> author:
    """Create an author from Name <mail>."""

def parse_message(message: str) -> ChangeMessage:
    """Parse a change message with its labels."""

def struct(**kwargs):
    """Create a value with these fields."""

def visibility(*args, **kwargs):
    """Do nothing. It exists for files that Bazel also loads."""

archive: Archive

class Archive:
    """Create and unpack archives."""

    def create(archive: Path, files: glob | None = None):
        """Create an archive from files."""

    def extract(
        archive: Path,
        type: str = "AUTO",
        destination_folder: Path | None = None,
        paths: glob | None = None,
    ):
        """Unpack an archive."""

authoring: Authoring

class Authoring:
    """Choose the author of changes in the destination."""

    def allowed(default: str, allowlist: list[str] = None, allow_predicate=None) -> authoring_class:
        """Keep the listed authors and use the default for others."""

    def overwrite(default: str) -> authoring_class:
        """Always use the default author."""

    def pass_thru(default: str) -> authoring_class:
        """Always keep the author of the origin."""

buildozer: Buildozer

class Buildozer:
    """Edit BUILD files with buildozer."""

    def batch(transforms: list[transformation]) -> transformation:
        """Run several buildozer transformations as one."""

    def cmd(forward: str, reverse: str | None = None) -> Command:
        """Describe a buildozer command and how to undo it."""

    def create(
        target: str,
        rule_type: str,
        commands: list[str] | list[Command] = [],
        before: str = "",
        after: str = "",
    ) -> transformation:
        """Create a target in a BUILD file."""

    def delete(
        target: str,
        rule_type: str = "",
        recreate_commands: list[str] | list[Command] = [],
        before: str = "",
        after: str = "",
    ) -> transformation:
        """Delete a target from a BUILD file."""

    def modify(target: str | list[str], commands: list[str] | list[Command]) -> transformation:
        """Run buildozer commands on a target."""

    def print(ctx: TransformWork, attr: str, target: str) -> str:
        """Return an attribute of a target."""

core: Core

class Core:
    """Define migrations and change files."""

    console: console
    """Print messages."""

    main_config_path: str
    """The path of the config file that Copybara started with."""

    def action(impl: function, params: dict = {}) -> dynamic.action:
        """Create an action from a function."""

    def action_migration(
        name: str,
        origin: trigger,
        endpoints: struct,
        action,
        description: str | None = None,
        filesystem: bool = False,
    ):
        """Define a migration that runs an action."""

    def autopatch_config(
        header: str | None = None,
        suffix: str = ".patch",
        directory_prefix: str | None = "",
        directory: str | None = "AUTOPATCHES",
        strip_file_names_and_line_numbers: bool = False,
        strip_file_names: bool = False,
        strip_line_numbers: bool = False,
        paths: glob | list[str] | None = None,
    ) -> core.autopatch_config:
        """Configure patch files that Copybara writes itself."""

    def consistency_file_config(
        path: str = "do-not-edit.bara.consistency",
        exclude_build_files: bool = False,
        patch_file_path: str | None = None,
        patch_path_prefix_to_strip: str | None = None,
        patch_file_description: str | None = None,
        workflow_name=None,
    ) -> core.consistency_file_config:
        """Configure the consistency file."""

    def convert_encoding(before: str, after: str, paths: glob) -> transformation:
        """Change the text encoding of files."""

    def copy(
        before: str,
        after: str,
        paths: glob | list[str] | None = glob(["**"]),
        overwrite: bool = False,
        regex_groups: dict = {},
    ) -> transformation:
        """Copy files."""

    def custom_version_selector(
        comparator: function,
        regex_filter: str | None = None,
    ) -> VersionSelector:
        """Select a version with your own comparison."""

    def dynamic_feedback(impl: function, params: dict = {}) -> dynamic.action:
        """Create a feedback action from a function."""

    def dynamic_transform(impl: function, params: dict = {}) -> transformation:
        """Create a transformation from a function."""

    def fail_with_noop(msg: str) -> dynamic.action:
        """Stop the migration because there is nothing to do."""

    def feedback(
        name: str,
        origin: trigger,
        destination: endpoint_provider,
        actions=[],
        action=None,
        description: str | None = None,
    ):
        """Define a migration of data about changes, such as review results."""

    def filter_replace(
        regex: str,
        mapping={},
        group: int | None = ...,
        paths: glob | list[str] | None = glob(["**"]),
        reverse: str | None = ...,
    ) -> filter_replace:
        """Find parts of the text and replace inside them."""

    def format(format: str, args: list) -> str:
        """Format a string as Java does."""

    def latest_version(format: str, regex_groups: dict = {}) -> VersionSelector:
        """Select the latest version that matches a format."""

    def merge_import_config(
        package_path: str,
        paths: glob | list[str] | None = None,
        use_consistency_file: bool = False,
        merge_strategy: str = "DIFF3",
    ) -> core.merge_import_config:
        """Configure how imports merge with changes in the destination."""

    def move(
        before: str,
        after: str,
        paths: glob | list[str] | None = glob(["**"]),
        overwrite: bool = False,
        regex_groups: dict = {},
    ) -> transformation:
        """Move files."""

    def remove(paths: glob) -> transformation:
        """Remove files."""

    def rename(
        before: str,
        after: str,
        paths: glob | list[str] | None = glob(["**"]),
        overwrite: bool = False,
        suffix: bool = False,
    ) -> transformation:
        """Rename files by the end of their paths."""

    def replace(
        before: str,
        after: str,
        regex_groups: dict = {},
        paths: glob | list[str] | None = glob(["**"]),
        first_only: bool = False,
        multiline: bool = False,
        repeated_groups: bool = False,
        ignore: list = [],
    ) -> transformation:
        """Replace text in files."""

    def replace_mapper(mapping: list[transformation], all: bool = False) -> mapping_function:
        """Use a list of replacements as a mapping."""

    def reverse(transformations: list[transformation]) -> list[transformation]:
        """Return the transformations that undo the given ones."""

    def todo_replace(
        tags: list[str] = ["TODO", "NOTE"],
        mapping: dict = {},
        mode: str = "MAP_OR_IGNORE",
        paths: glob | list[str] | None = glob(["**"]),
        default: str | None = None,
        ignore: str | None = None,
    ) -> transformation:
        """Replace the names in TODO comments."""

    def transform(
        transformations: list[transformation],
        reversal: list[transformation] | None = ...,
        name=None,
        ignore_noop: bool | None = None,
        noop_behavior: str | None = NOOP_IF_ANY_NOOP,
    ) -> transformation:
        """Group transformations, with a way to undo them."""

    def verify_match(
        regex: str,
        paths: glob | list[str] | None = glob(["**"]),
        verify_no_match: bool = False,
        also_on_reversal: bool = False,
        failure_message=None,
    ) -> transformation:
        """Check that files match a pattern, or do not."""

    def workflow(
        name: str,
        origin: origin,
        destination: destination,
        authoring: authoring_class,
        transformations: list = [],
        origin_files: glob | list[str] | None = glob(["**"]),
        destination_files: glob | list[str] | None = glob(["**"]),
        mode: str = "SQUASH",
        reversible_check: bool | None = ...,
        check_last_rev_state: bool = False,
        ask_for_confirmation: bool = False,
        dry_run: bool = False,
        after_migration: list = [],
        after_workflow: list = [],
        change_identity: str | None = None,
        set_rev_id: bool = True,
        smart_prune: bool = False,
        merge_import: bool | core.merge_import_config | None = None,
        autopatch_config: core.autopatch_config | None = None,
        after_merge_transformations: list = [],
        migrate_noop_changes: bool = False,
        experimental_custom_rev_id: str | None = None,
        custom_rev_id: str | None = None,
        description: str | None = None,
        checkout: bool = True,
        reversible_check_ignore_files: glob | list[str] | None = None,
        consistency_file_path: str | None = None,
        consistency_file: bool | core.consistency_file_config | None = None,
    ):
        """Define a migration of code from an origin to a destination."""

credentials: Credentials

class Credentials:
    """Describe where secrets come from."""

    def static_secret(name: str, secret: str) -> CredentialIssuer:
        """Hold a secret that is written in the config."""

    def static_value(value: str) -> CredentialIssuer:
        """Hold a value that is safe to print."""

    def toml_key_source(dot_path: str) -> CredentialIssuer:
        """Read a secret from the TOML credential file."""

    def username_password(
        username: CredentialIssuer,
        password: CredentialIssuer,
    ) -> UsernamePasswordIssuer:
        """Pair a user name with a password."""

datetime: Datetime

class Datetime:
    """Work with dates and times."""

    def fromtimestamp(timestamp: int = 0, tz: str = "America/Los_Angeles") -> StarlarkDateTime:
        """Return the time of a Unix timestamp."""

    def now(tz: str = "America/Los_Angeles") -> StarlarkDateTime:
        """Return the current time."""

folder: Folder

class Folder:
    """Use local directories."""

    def destination() -> destination:
        """Write to a local directory."""

    def origin(
        materialize_outside_symlinks: bool | None = None,
        inside_symlinks_mode: str | None = None,
        outside_symlinks_mode: str | None = None,
        broken_symlinks_mode: str | None = None,
    ) -> origin:
        """Read from a local directory."""

format: Format

class Format:
    """Format code."""

    def buildifier(
        paths: glob | list[str] | None = glob(["**.bzl", "**/BUILD", "BUILD"]),
        type: str | None = "auto",
        lint: str | None = "OFF",
        lint_warnings: list[str] = [],
    ) -> transformation:
        """Format BUILD files with buildifier."""

git: Git

class Git:
    """Work with git repositories and their hosts."""

    def gitlab_origin(
        url: str,
        ref: str | None = None,
        submodules: str = "NO",
        excluded_submodules: list[str] = [],
        first_parent: bool = True,
        partial_fetch: bool = False,
        patch: transformation | None = None,
        describe_version: bool | None = None,
        version_selector: VersionSelector | None = None,
        primary_branch_migration: bool = False,
        enable_lfs: bool = False,
        credentials: UsernamePasswordIssuer | None = None,
    ) -> origin:
        """Read from a GitLab repository. Not in the reference."""

    def gitlab_mr_origin(
        url: str,
        credentials: UsernamePasswordIssuer | None = None,
        partial_fetch: bool = False,
        use_merge_commit: bool = False,
        describe_version: bool = True,
        first_parent: bool = True,
        submodules: str = "NO",
        excluded_submodules: list[str] = [],
        patch: transformation | None = None,
    ) -> origin:
        """Read from GitLab merge requests. Not in the reference."""

    def gitlab_mr_destination(
        url: str,
        credentials: UsernamePasswordIssuer,
        *,
        source_branch: str | None = None,
        target_branch: str,
        title: str | None = None,
        body: str | None = None,
        assignees: list[str] = [],
        allow_empty_diff: bool = False,
        allow_empty_diff_merge_statuses: list[str] = [],
        partial_fetch: bool = False,
        integrates: list[git_integrate] | None = None,
        checker: checker | None = None,
    ) -> destination:
        """Create GitLab merge requests. Not in the reference."""

    def destination(
        url: str,
        push: str = "master",
        tag_name: str | None = None,
        tag_msg: str | None = None,
        fetch: str | None = None,
        partial_fetch: bool = False,
        integrates: list[git_integrate] | None = None,
        primary_branch_migration: bool = False,
        checker: checker | None = None,
        credentials: UsernamePasswordIssuer | None = None,
    ) -> destination:
        """Push commits to a git repository."""

    def gerrit_api(
        url: str,
        checker: checker | None = None,
        allow_submit: bool = False,
    ) -> endpoint_provider:
        """Use the Gerrit API in an action."""

    def gerrit_destination(
        url: str,
        fetch: str,
        push_to_refs_for: str | None = ...,
        submit: bool = False,
        partial_fetch: bool = False,
        notify: str | None = None,
        change_id_policy: str = "FAIL_IF_PRESENT",
        allow_empty_diff_patchset: bool = True,
        reviewers: list = [],
        cc: list = [],
        labels: list = [],
        api_checker: checker | None = None,
        integrates: list[git_integrate] | None = None,
        topic: str | None = None,
        gerrit_submit: bool = False,
        primary_branch_migration: bool = False,
        checker: checker | None = None,
        credentials: UsernamePasswordIssuer | None = None,
        allow_empty_diff_patchset_check_labels: list = [],
    ) -> destination:
        """Create changes in Gerrit."""

    def gerrit_origin(
        url: str,
        ref: str | None = None,
        submodules: str = "NO",
        excluded_submodules: list[str] = [],
        first_parent: bool = True,
        partial_fetch: bool = False,
        api_checker: checker | None = None,
        patch: transformation | None = None,
        branch: str | None = None,
        describe_version: bool | None = None,
        ignore_gerrit_noop: bool = False,
        primary_branch_migration: bool = False,
        import_wip_changes: bool = True,
    ) -> origin:
        """Read changes from Gerrit."""

    def gerrit_trigger(
        url: str,
        checker: checker | None = None,
        events: list[str] | dict[str, list] | None = [],
        allow_submit: bool = False,
        commit_message_label: str | None = None,
    ) -> trigger:
        """Start a migration on Gerrit events."""

    def github_api(
        url: str,
        checker: checker | None = None,
        credentials: UsernamePasswordIssuer | None = None,
    ) -> endpoint_provider:
        """Use the GitHub API in an action."""

    def github_destination(
        url: str,
        push: str = "master",
        fetch: str | None = None,
        pr_branch_to_update: str | None = None,
        partial_fetch: bool = False,
        delete_pr_branch: bool | None = False,
        integrates: list[git_integrate] | None = None,
        api_checker: checker | None = None,
        primary_branch_migration: bool = False,
        tag_name: str | None = None,
        tag_msg: str | None = None,
        checker: checker | None = None,
        credentials: UsernamePasswordIssuer | None = None,
        push_to_fork=False,
        github_host_name: str = "github.com",
    ) -> destination:
        """Push commits to a GitHub branch."""

    def github_origin(
        url: str,
        ref: str | None = None,
        submodules: str = "NO",
        excluded_submodules: list[str] = [],
        first_parent: bool = True,
        partial_fetch: bool = False,
        patch: transformation | None = None,
        describe_version: bool | None = None,
        version_selector: VersionSelector | None = None,
        primary_branch_migration: bool = False,
        enable_lfs: bool = False,
        credentials: UsernamePasswordIssuer | None = None,
        repo_id: str | None = None,
        github_host_name: str = "github.com",
    ) -> origin:
        """Read from a GitHub repository."""

    def github_pr_destination(
        url: str,
        destination_ref: str = "master",
        pr_branch: str | None = None,
        partial_fetch: bool = False,
        allow_empty_diff: bool = True,
        allow_empty_diff_merge_statuses: list[str] = [],
        allow_empty_diff_check_suites_to_conclusion: dict[str, str] = {},
        title: str | None = None,
        body: str | None = None,
        assignees: list[str] = [],
        integrates: list[git_integrate] | None = None,
        api_checker: checker | None = None,
        update_description: bool = False,
        primary_branch_migration: bool = False,
        checker: checker | None = None,
        draft: bool = False,
        credentials: UsernamePasswordIssuer | None = None,
        github_host_name: str = "github.com",
    ) -> destination:
        """Create GitHub pull requests."""

    def github_pr_origin(
        url: str,
        use_merge: bool = False,
        required_labels: list[str] = [],
        required_status_context_names: list[str] = [],
        required_check_runs: list[str] = [],
        retryable_labels: list[str] = [],
        submodules: str = "NO",
        excluded_submodules: list[str] = [],
        baseline_from_branch: bool = False,
        first_parent: bool = True,
        partial_fetch: bool = False,
        state: str = "OPEN",
        review_state: str | None = None,
        review_approvers: list[str] | None = ["COLLABORATOR", "MEMBER", "OWNER"],
        api_checker: checker | None = None,
        patch: transformation | None = None,
        branch: str | None = None,
        describe_version: bool | None = None,
        credentials: UsernamePasswordIssuer | None = None,
        github_host_name: str = "github.com",
    ) -> origin:
        """Read from GitHub pull requests."""

    def github_trigger(
        url: str,
        checker: checker | None = None,
        events: list[str] | dict[str, list] = [],
        credentials: UsernamePasswordIssuer | None = None,
    ) -> trigger:
        """Start a migration on GitHub events."""

    def integrate(
        label: str = "COPYBARA_INTEGRATE_REVIEW",
        strategy: str = "FAKE_MERGE_AND_INCLUDE_FILES",
        ignore_errors: bool = True,
        allow_unrelated_history: bool = False,
        merge_commit_message: str = "${MERGE_MSG}",
        allow_protocol_ref: bool = False,
        allowed_ref_prefixes: list[str] = [],
    ) -> git_integrate:
        """Merge a change that a label names."""

    def latest_version(
        refspec_format: str = "refs/tags/${n0}.${n1}.${n2}",
        refspec_groups: dict = {"n0": "[0-9]+", "n1": "[0-9]+", "n2": "[0-9]+"},
    ) -> VersionSelector:
        """Old name of core.latest_version for git tags."""

    def mirror(
        name: str,
        origin: str,
        destination: str,
        refspecs: list[str] = ["refs/heads/*"],
        prune: bool = False,
        partial_fetch: bool = False,
        description: str | None = None,
        action=None,
        origin_checker: checker | None = None,
        destination_checker: checker | None = None,
        origin_credentials: UsernamePasswordIssuer | None = None,
        destination_credentials: UsernamePasswordIssuer | None = None,
    ):
        """Copy references between git repositories."""

    def origin(
        url: str,
        ref: str | None = None,
        submodules: str = "NO",
        excluded_submodules: list[str] = [],
        include_branch_commit_logs: bool = False,
        first_parent: bool = True,
        partial_fetch: bool = False,
        patch: transformation | None = None,
        describe_version: bool | None = None,
        version_selector: VersionSelector | None = None,
        primary_branch_migration: bool = False,
        credentials: UsernamePasswordIssuer | None = None,
        repo_id: str | None = None,
    ) -> origin:
        """Read from a git repository."""

    def review_input(
        labels: dict = {},
        message: str | None = None,
        tag: str | None = None,
        notify: str | None = "ALL",
    ) -> SetReviewInput:
        """Describe a review to post on Gerrit."""

go: Go

class Go:
    """Work with Go modules."""

    def go_proxy_resolver(module: str, auth: AuthInterceptor | None = None) -> VersionResolver:
        """Resolve versions with a Go module proxy."""

    def go_proxy_version_list(
        module: str,
        ref: str | None = None,
        auth: AuthInterceptor | None = None,
    ) -> goproxy_version_list:
        """List the versions that a Go module proxy has."""

hashing: Hashing

class Hashing:
    """Compute checksums."""

    def path_md5_sum(path: Path) -> str:
        """Return the MD5 checksum of a file."""

    def path_sha256_sum(path: Path) -> str:
        """Return the SHA-256 checksum of a file."""

    def str_sha256_sum(input: list[str] | str) -> str:
        """Return the SHA-256 checksum of strings."""

hg: Hg

class Hg:
    """Work with Mercurial repositories."""

    def origin(url: str, ref: str = "default") -> origin:
        """Read from a Mercurial repository."""

html: Html

class Html:
    """Read HTML."""

    def xpath(content: str, expression: str) -> list[html_element]:
        """Select elements with an XPath expression."""

http: Http

class Http:
    """Send HTTP requests."""

    def bearer_auth(creds: CredentialIssuer) -> BearerInterceptor:
        """Sign in with a bearer token."""

    def endpoint(
        host: str = "",
        checker: checker | None = None,
        hosts: list = [],
        issuers: dict | None = {},
    ) -> endpoint_provider:
        """Use HTTP hosts in an action."""

    def host(
        host: str,
        auth: AuthInterceptor | UsernamePasswordIssuer | None = None,
    ) -> HostCredential:
        """Describe a host and how to sign in."""

    def json(body={}) -> HttpEndpointJsonContent:
        """Send a JSON body."""

    def multipart_form(parts: list = []) -> HttpEndpointMultipartFormContent:
        """Send a form with several parts."""

    def multipart_form_file(
        name: str,
        path: Path,
        content_type: str = "application/octet-stream",
        filename: str | None = None,
    ) -> HttpEndpointFormPart:
        """Describe a file in a form."""

    def multipart_form_text(name: str, text: str) -> HttpEndpointFormPart:
        """Describe a text in a form."""

    def trigger(
        hosts: list = [],
        issuers: dict | None = {},
        checker: checker | None = None,
    ) -> trigger:
        """Start a migration for HTTP hosts."""

    def url_encode(input: str) -> str:
        """Encode a string for a URL."""

    def urlencoded_form(body: dict = {}) -> HttpEndpointUrlEncodedFormContent:
        """Send a form as URL-encoded text."""

    def username_password_auth(creds: UsernamePasswordIssuer) -> UsernamePasswordInterceptor:
        """Sign in with a user name and password."""

jj: Jj

class Jj:
    """Work with Jujutsu."""

    def patch_on_baseline_and_rebase(
        transformations: list[transformation],
        baseline_reconstruction_method: str,
    ) -> transformation:
        """Apply patches to the old baseline and rebase them."""

json: Json

class Json:
    """Read and write JSON."""

    def decode(x: str, default=...):
        """Parse a JSON string."""

    def encode(x) -> str:
        """Write a value as JSON."""

    def encode_indent(x, *, prefix: str = "", indent: str = "\t") -> str:
        """Write a value as JSON over several lines."""

    def indent(s: str, *, prefix: str = "", indent: str = "\t") -> str:
        """Put JSON text over several lines."""

metadata: Metadata

class Metadata:
    """Change the message and the author of changes."""

    def add_header(
        text: str,
        ignore_label_not_found: bool = False,
        new_line: bool = True,
    ) -> transformation:
        """Add a line before the message."""

    def expose_label(
        name: str,
        new_name: str | None = ...,
        separator: str = "=",
        ignore_label_not_found: bool = True,
        all: bool = False,
        concat_separator=None,
    ) -> transformation:
        """Add a hidden label to the message."""

    def map_author(
        authors: dict,
        reversible: bool = False,
        noop_reverse: bool = False,
        fail_if_not_found: bool = False,
        reverse_fail_if_not_found: bool = False,
        map_all_changes: bool = False,
    ) -> transformation:
        """Replace authors by a table."""

    def map_references(
        before: str,
        after: str,
        regex_groups: dict = {},
        additional_import_labels: list[str] = [],
    ) -> transformation:
        """Rewrite references to other changes."""

    def remove_label(name: str) -> transformation:
        """Remove a label from the message."""

    def replace_message(text: str, ignore_label_not_found: bool = False) -> transformation:
        """Replace the message."""

    def restore_author(
        label: str = "ORIGINAL_AUTHOR",
        separator: str = "=",
        search_all_changes: bool = False,
    ) -> transformation:
        """Use the author that a label holds."""

    def save_author(label: str = "ORIGINAL_AUTHOR", separator: str = "=") -> transformation:
        """Store the author in a label."""

    def scrubber(
        regex: str,
        msg_if_no_match: str | None = None,
        fail_if_no_match: bool = False,
        replacement: str = "",
    ) -> transformation:
        """Remove part of the message."""

    def squash_notes(
        prefix: str = 'Copybara import of the project:\n\n',
        max: int = 100,
        compact: bool = True,
        show_ref: bool = True,
        show_author: bool = True,
        show_description: bool = True,
        oldest_first: bool = False,
        use_merge: bool = True,
    ) -> transformation:
        """Write one message for all changes of a squash."""

    def use_last_change(
        author: bool = True,
        message: bool = True,
        default_message: str | None = None,
        use_merge: bool = True,
    ) -> transformation:
        """Use the message and author of the last change."""

    def verify_match(regex: str, verify_no_match: bool = False) -> transformation:
        """Check that the message matches a pattern, or does not."""

npm: Npm

class Npm:
    """Work with npm packages. Not in the reference."""

    def npm_resolver(
        package_name: str,
        registry_url: str = "https://registry.npmjs.com",
        auth: AuthInterceptor | None = None,
    ):
        """Resolve versions with an npm registry."""

    def npm_version_list(
        package_name: str,
        registry_url: str = "https://registry.npmjs.com",
        auth: AuthInterceptor | None = None,
    ):
        """List the versions that an npm registry has."""

patch: Patch

class Patch:
    """Apply patch files."""

    def apply(
        patches: list[str] = [],
        excluded_patch_paths: list[str] = [],
        series: str | None = None,
        strip: int = 1,
        directory: str = "",
        validation_level: str = "OPTIONAL_SERIES",
    ) -> transformation:
        """Apply patch files."""

    def quilt_apply(
        series: str,
        directory: str = "",
        validation_level: str = "FULL",
        strip_hunk_headers: bool = False,
    ) -> transformation:
        """Apply patch files with Quilt and update them."""

    def resolve_series(
        series: str,
        excluded_patch_paths: list[str] = [],
        strip: int = 1,
        directory: str = "",
        validation_level: str = "OPTIONAL_SERIES",
    ) -> list[transformation]:
        """Return one transformation for each patch of a series file."""

python: Python

class Python:
    """Work with Python packages."""

    def parse_metadata(path: Path) -> list[tuple]:
        """Read the METADATA file of a package."""

random: Random

class Random:
    """Random choices."""

    def sample(population: list, k: int) -> list:
        """Return items that are chosen at random."""

re2: Re2

class Re2:
    """Regular expressions."""

    def compile(regex: str) -> re2_pattern:
        """Compile a regular expression."""

    def quote(string: str) -> str:
        """Quote text for a regular expression."""

remotefiles: Remotefiles

class Remotefiles:
    """Read files from the web."""

    def github_archive(
        project: str = ...,
        revision: str = ...,
        type: str = "TARBALL",
        auth: AuthInterceptor | None = None,
    ):
        """Describe an archive of a GitHub commit. Not in the reference."""

    def origin(
        author: str = "Copybara ",
        message: str = "Placeholder message",
        unpack_method: str = "AS_IS",
        archive_source: str = "",
        version_list: VersionList | None = None,
        origin_version_selector: VersionSelector | None = None,
        version_resolver: VersionResolver | None = None,
        auth: AuthInterceptor | None = None,
    ) -> origin:
        """Read from files on the web."""

rust: Rust

class Rust:
    """Work with Rust crates. Not in the reference."""

    def check_version_requirement(requirement: str, version: str) -> bool:
        """Tell whether a version meets a Cargo requirement."""

    def crates_io_version_list(
        crate: str,
        match_pre_release_versions: bool = False,
        ignore_yanked_versions: bool = True,
        auth: AuthInterceptor | None = None,
    ):
        """List the versions that crates.io has."""

    def crates_io_version_resolver(
        crate: str,
        match_pre_release_versions: bool = False,
        auth: AuthInterceptor | None = None,
    ):
        """Resolve versions with crates.io."""

    def crates_io_version_selector(requirement: str, allow_epochs: bool = False) -> VersionSelector:
        """Select the latest version that meets a Cargo requirement."""

    def create_version_requirement(
        requirement: str,
        allow_epochs: bool = False,
    ) -> rust_version_requirement:
        """Create a Cargo requirement."""

    def download_fuzzers(
        ctx: TransformWork,
        crate_path: Path,
        fuzz_excludes: list[str] | None = None,
        crate_name: str | None = None,
        repo_url: str | None = None,
    ):
        """Download the fuzzers of a crate."""

toml: Toml

class Toml:
    """Read TOML."""

    def parse(content: str) -> TomlContent:
        """Parse TOML text."""

xml: Xml

class Xml:
    """Read XML."""

    def xpath(content: str, expression: str, type: str):
        """Select values with an XPath expression."""

class console:
    """Prints messages while Copybara runs."""

    ...

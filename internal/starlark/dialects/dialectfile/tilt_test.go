package dialectfile_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/albertocavalcante/sky/internal/starlark/dialects/dialectfile"
)

// The signatures in dialects/tilt.pyi accept what Tilt accepts. The expectations are
// from the UnpackArgs calls in internal/tiltfile of Tilt v0.38.0 (commit 56d5c6be). Sky
// does not check the arguments of a call, so bind does it here as Tilt would.
func TestTiltSignatures(t *testing.T) {
	f, err := dialectfile.Read(filepath.Join(root, "dialects", "tilt.pyi"))
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string][]dialectfile.Param{}
	classes := map[string][]dialectfile.Decl{}
	for _, c := range f.Classes {
		classes[c.Name] = c.Members
	}
	var add func(prefix string, decls []dialectfile.Decl)
	add = func(prefix string, decls []dialectfile.Decl) {
		for _, d := range decls {
			if d.Kind == dialectfile.Value {
				add(prefix+d.Name+".", classes[d.Type])
			} else {
				funcs[prefix+d.Name] = d.Params
			}
		}
	}
	add("", f.Decls)

	for _, tt := range []struct {
		call string // the function, the number of positional arguments and the names of the others
		ok   bool
	}{
		{"local_resource 1 serve_cmd", true},
		{"test 1 serve_cmd", true},
		{"blob 0 input", true},
		{"custom_build 3 container_args", true},
		{"dc_resource 1 image", true},
		{"docker_build 2 cache", true},
		{"enable_feature 0 msg", true},
		{"exit 0", true},
		{"fall_back_on 0 paths", true},
		{"helm 0 paths", true},
		{"k8s_kind 1 image_object", true},
		{"k8s_kind 2", false},
		{"kustomize 0 paths", true},
		{"link 1", true},
		{"listdir 0 dir", true},
		{"module 1 name", true},
		{"module 0 name", false},
		{"os.path.join 0", true},
		{"os.unsetenv 1", true},
		{"os.unsetenv 2", false},
		{"read_file 0 paths", true},
		{"read_json 0 paths", true},
		{"read_yaml 0 paths", true},
		{"read_yaml_stream 0 paths", true},
		{"secret_settings 0", false},
		{"shlex.quote 0 name", true},
		{"watch_file 0 paths", true},
		{"watch_settings 0", true},
		{"workload_to_resource_function 0 func", true},
		{"v1alpha1.disable_source 0 every_config_map", true},
		{"v1alpha1.extension_repo 1 load_host git_subpath", true},
		{"v1alpha1.forward 0 name path", true},
		{"v1alpha1.kubernetes_apply 1 apply_cmd delete_cmd cluster server_side_apply", true},
		{"v1alpha1.kubernetes_apply 1 cmd", false},
		{"v1alpha1.kubernetes_discovery 1 cluster", true},
		{"v1alpha1.ui_input_spec 0 name choice", true},
	} {
		fields := strings.Fields(tt.call)
		var positional int
		if _, err := fmt.Sscan(fields[1], &positional); err != nil {
			t.Fatal(err)
		}
		params, known := funcs[fields[0]]
		if !known {
			t.Errorf("%s: not declared", fields[0])
		} else if err := bind(params, positional, fields[2:]); (err == nil) != tt.ok {
			t.Errorf("%s: %v, want accepted %v", tt.call, err, tt.ok)
		}
	}

	// A positional argument goes to the parameter at its place, so the order counts.
	for name, want := range map[string]string{
		"custom_build": "ref command deps tag disable_push skips_local_docker live_update match_in_env_vars " +
			"ignore entrypoint container_args command_bat_val",
		"dc_resource": "name image trigger_mode resource_deps infer_links links",
		"docker_build": "ref context build_args dockerfile dockerfile_contents cache live_update match_in_env_vars " +
			"ignore only entrypoint container_args target ssh secret network extra_tag",
		"v1alpha1.pod_log_stream_template_spec": "since_time only_containers ignore_containers",
		"v1alpha1.start_on_spec":                "start_after ui_buttons",
	} {
		var got []string
		for _, p := range funcs[name] {
			got = append(got, p.Name)
		}
		if n := len(strings.Fields(want)); len(got) < n || !slices.Equal(got[:n], strings.Fields(want)) {
			t.Errorf("%s: parameters %q, want them to start with %q", name, got, want)
		}
	}
}

// bind reports why the parameters do not take a call with these arguments.
func bind(params []dialectfile.Param, positional int, keywords []string) error {
	given := map[string]bool{}
	variadic, kwargs := false, false
	for _, p := range params {
		switch {
		case p.Variadic:
			variadic, positional = true, 0
		case p.KWArgs:
			kwargs = true
		case positional > 0 && !p.KeywordOnly:
			given[p.Name] = true
			positional--
		}
	}
	if positional > 0 && !variadic {
		return fmt.Errorf("%d positional arguments too many", positional)
	}
	for _, name := range keywords {
		i := slices.IndexFunc(params, func(p dialectfile.Param) bool {
			return p.Name == name && !p.PositionalOnly && !p.Variadic && !p.KWArgs
		})
		switch {
		case i < 0 && !kwargs:
			return fmt.Errorf("unexpected keyword argument %s", name)
		case i >= 0 && given[name]:
			return fmt.Errorf("two values for %s", name)
		case i >= 0:
			given[name] = true
		}
	}
	for _, p := range params {
		if p.Required && !given[p.Name] {
			return fmt.Errorf("missing argument %s", p.Name)
		}
	}
	return nil
}

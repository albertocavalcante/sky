package workspacecheck

import (
	"path"
	"path/filepath"

	"github.com/albertocavalcante/sky/internal/starlark/resolver"
	"github.com/albertocavalcante/sky/internal/starlark/source"
	"go.starlark.net/syntax"
)

type repoBinding struct {
	nonDev bool
	dev    bool
}

type moduleInfo struct {
	// present is true when MODULE.bazel exists and parsed cleanly.
	present bool

	// name and repoName are from module(name = ..., repo_name = ...).
	name     string
	repoName string

	// apparent tracks every apparent repository name bound in MODULE.bazel
	// (via module(), bazel_dep(), use_repo(), or use_repo_rule() calls) and
	// whether it was declared in dev and/or non-dev contexts.
	apparent map[string]repoBinding

	// renamedDeps maps bazel_dep(name = "foo", repo_name = "bar") -> "bar"
	// (when repo_name != "" and repo_name != name).
	renamedDeps map[string]string

	// extensionFiles maps the files of this repository that use_extension() or
	// use_repo_rule() names, by slash-separated path below the root, to whether they
	// do so in dev and/or non-dev contexts.
	extensionFiles map[string]repoBinding
}

// isSelfRepo reports whether apparentRepo refers to the main module itself.
func (m *moduleInfo) isSelfRepo(apparentRepo string) bool {
	if m == nil || !m.present || apparentRepo == "" {
		return false
	}
	if m.repoName != "" && apparentRepo == m.repoName {
		return true
	}
	if m.name != "" && apparentRepo == m.name {
		// If another declaration explicitly bound m.name to an external dep,
		// do not confuse it with the main module when repo_name was overridden.
		if m.repoName != "" {
			if _, ok := m.apparent[m.name]; ok {
				return false
			}
		}
		return true
	}
	return false
}

// isDevOnlyRepo reports whether apparentRepo is declared ONLY with
// dev_dependency = True in MODULE.bazel.
func (m *moduleInfo) isDevOnlyRepo(apparentRepo string) bool {
	if m == nil || !m.present {
		return false
	}
	b, ok := m.apparent[apparentRepo]
	return ok && b.dev && !b.nonDev
}

// renamedTarget returns the aliased repo_name if origName was aliased via
// bazel_dep(name = origName, repo_name = alias) and origName has NO apparent
// binding in MODULE.bazel.
func (m *moduleInfo) renamedTarget(origName string) (string, bool) {
	if m == nil || !m.present {
		return "", false
	}
	alias, ok := m.renamedDeps[origName]
	if !ok {
		return "", false
	}
	if _, bound := m.apparent[origName]; bound {
		return "", false
	}
	return alias, true
}

func (m *moduleInfo) addApparent(name string, isDev bool) {
	if name != "" {
		bind(m.apparent, name, isDev)
	}
}

func bind(bindings map[string]repoBinding, key string, isDev bool) {
	b := bindings[key]
	if isDev {
		b.dev = true
	} else {
		b.nonDev = true
	}
	bindings[key] = b
}

// addExtensionFiles records the files of this repository from which a module file uses
// extensions and repository rules. A repository rule counts as not dev. Labels in
// included files are relative to the root package, too.
func (m *moduleInfo) addExtensionFiles(file *syntax.File) {
	syntax.Walk(file, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		fn, ok := call.Fn.(*syntax.Ident)
		if !ok {
			return true
		}
		keyword, isDev := "", false
		switch fn.Name {
		case "use_extension":
			keyword, isDev = "extension_bzl_file", kwBoolTrue(call, "dev_dependency")
		case "use_repo_rule":
			keyword = "repo_rule_bzl_file"
		default:
			return true
		}
		label, ok := kwString(call, keyword)
		if !ok && len(call.Args) > 0 {
			if lit, isLiteral := call.Args[0].(*syntax.Literal); isLiteral {
				label, ok = lit.Value.(string)
			}
		}
		if !ok || !resolver.IsLabel(label) {
			return true
		}
		l, err := resolver.ParseLabel(label)
		if err == nil && (l.Repo == "" || l.Main || l.Repo == m.name || l.Repo == m.repoName) {
			bind(m.extensionFiles, path.Join(l.Package, l.File), isDev)
		}
		return true
	})
}

// isDevOnlyExtension reports whether MODULE.bazel uses the extensions of the file at
// rel only with dev_dependency = True. Bazel does not evaluate it for consumers then.
func (m *moduleInfo) isDevOnlyExtension(rel string) bool {
	b := m.extensionFiles[rel]
	return b.dev && !b.nonDev
}

// loadModuleInfo parses <repoRoot>/MODULE.bazel (and any include()d segments)
// if present. Returns nil if MODULE.bazel does not exist or fails to parse.
func (c *check) loadModuleInfo(repoRoot string) *moduleInfo {
	modPath := filepath.Join(repoRoot, "MODULE.bazel")
	if !c.fileExists(modPath) {
		return nil
	}
	info := &moduleInfo{
		apparent:       make(map[string]repoBinding),
		renamedDeps:    make(map[string]string),
		extensionFiles: make(map[string]repoBinding),
	}
	visited := make(map[string]bool)
	if !c.parseModuleFile(repoRoot, modPath, info, visited) {
		return nil
	}
	info.present = true
	return info
}

func (c *check) parseModuleFile(repoRoot, modPath string, info *moduleInfo, visited map[string]bool) bool {
	clean := filepath.Clean(modPath)
	if visited[clean] {
		return true
	}
	visited[clean] = true

	src, err := c.readFile(clean)
	if err != nil {
		return false
	}
	file, err := parseBazelStarlark(clean, source.WithoutBOM(src))
	if err != nil || file == nil {
		return false
	}

	// Per-file local bindings for extension proxies and repo rule callables.
	extDev := make(map[string]bool)
	repoRules := make(map[string]bool)

	for _, stmt := range file.Stmts {
		switch s := stmt.(type) {
		case *syntax.AssignStmt:
			if s.Op != syntax.EQ {
				continue
			}
			lhs, ok := s.LHS.(*syntax.Ident)
			if !ok {
				continue
			}
			call, ok := s.RHS.(*syntax.CallExpr)
			if !ok {
				continue
			}
			fn, ok := call.Fn.(*syntax.Ident)
			if !ok {
				continue
			}
			switch fn.Name {
			case "use_extension":
				extDev[lhs.Name] = kwBoolTrue(call, "dev_dependency")
			case "use_repo_rule":
				repoRules[lhs.Name] = true
			}

		case *syntax.ExprStmt:
			call, ok := s.X.(*syntax.CallExpr)
			if !ok {
				continue
			}
			fn, ok := call.Fn.(*syntax.Ident)
			if !ok {
				continue
			}
			switch fn.Name {
			case "module":
				name, _ := kwString(call, "name")
				repoName, _ := kwString(call, "repo_name")
				if name != "" {
					info.name = name
				}
				if repoName != "" {
					info.repoName = repoName
				}
				if repoName != "" {
					info.addApparent(repoName, false)
				} else if name != "" {
					info.addApparent(name, false)
				}

			case "bazel_dep":
				name, hasName := kwString(call, "name")
				if !hasName || name == "" {
					continue
				}
				repoName, hasRepoName := kwString(call, "repo_name")
				isDev := kwBoolTrue(call, "dev_dependency")
				apparent := name
				if hasRepoName && repoName != "" {
					apparent = repoName
					if repoName != name {
						if _, exists := info.renamedDeps[name]; !exists {
							info.renamedDeps[name] = repoName
						}
					}
				}
				info.addApparent(apparent, isDev)

			case "use_repo":
				if len(call.Args) < 2 {
					continue
				}
				// First positional arg is the extension proxy identifier.
				extID, ok := call.Args[0].(*syntax.Ident)
				if !ok {
					continue
				}
				// If extID is unknown, conservatively treat as non-dev to prevent FPs.
				isDev := extDev[extID.Name]
				for _, arg := range call.Args[1:] {
					switch a := arg.(type) {
					case *syntax.Literal:
						if s, ok := a.Value.(string); ok && s != "" {
							info.addApparent(s, isDev)
						}
					case *syntax.BinaryExpr:
						if a.Op == syntax.EQ {
							if key, ok := a.X.(*syntax.Ident); ok && key.Name != "" {
								info.addApparent(key.Name, isDev)
							}
						}
					}
				}

			case "include":
				if len(call.Args) != 1 {
					continue
				}
				lit, ok := call.Args[0].(*syntax.Literal)
				if !ok {
					continue
				}
				labelStr, ok := lit.Value.(string)
				if !ok || !resolver.IsLabel(labelStr) {
					continue
				}
				lbl, err := resolver.ParseLabel(labelStr)
				if err != nil || lbl.Repo != "" {
					continue
				}
				var incPath string
				if lbl.Relative {
					incPath = filepath.Join(filepath.Dir(clean), filepath.FromSlash(lbl.File))
				} else {
					incPath = filepath.Join(repoRoot, filepath.FromSlash(lbl.Package), filepath.FromSlash(lbl.File))
				}
				if c.fileExists(incPath) {
					c.parseModuleFile(repoRoot, incPath, info, visited)
				}

			default:
				if repoRules[fn.Name] {
					if name, ok := kwString(call, "name"); ok && name != "" {
						isDev := kwBoolTrue(call, "dev_dependency")
						info.addApparent(name, isDev)
					}
				}
			}
		}
	}
	info.addExtensionFiles(file)
	return true
}

func kwString(call *syntax.CallExpr, keyName string) (string, bool) {
	for _, arg := range call.Args {
		bin, ok := arg.(*syntax.BinaryExpr)
		if !ok || bin.Op != syntax.EQ {
			continue
		}
		id, ok := bin.X.(*syntax.Ident)
		if !ok || id.Name != keyName {
			continue
		}
		lit, ok := bin.Y.(*syntax.Literal)
		if !ok {
			return "", false
		}
		s, ok := lit.Value.(string)
		return s, ok
	}
	return "", false
}

// kwBoolTrue reports whether keyName is explicitly set to the boolean literal
// True. Missing, False, or non-literal expressions conservatively return false.
func kwBoolTrue(call *syntax.CallExpr, keyName string) bool {
	for _, arg := range call.Args {
		bin, ok := arg.(*syntax.BinaryExpr)
		if !ok || bin.Op != syntax.EQ {
			continue
		}
		id, ok := bin.X.(*syntax.Ident)
		if !ok || id.Name != keyName {
			continue
		}
		val, ok := bin.Y.(*syntax.Ident)
		return ok && val.Name == "True"
	}
	return false
}

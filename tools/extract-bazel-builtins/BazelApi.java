// Generate Sky textprotos from the Starlark API in Bazel's own server jar.
// Run through api.sh so the input is verified before any class is loaded.
import com.google.protobuf.ByteString;
import com.google.protobuf.TextFormat;
import java.lang.reflect.Method;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.TreeMap;
import net.starlark.java.annot.Param;
import net.starlark.java.annot.StarlarkMethod;
import net.starlark.java.eval.StarlarkSemantics;

class BazelApi {
  public static void main(String[] args) throws Exception {
    var out = Path.of(args[0]);
    var globals = functions("values",
        "starlarkbuildapi.StarlarkRuleFunctionsApi",
        "starlarkbuildapi.StarlarkBuildApiGlobals",
        "starlarkbuildapi.config.ConfigGlobalLibraryApi",
        "starlarkbuildapi.repository.RepositoryModuleApi",
        "starlarkbuildapi.core.StructApi$StructProviderApi",
        "collect.nestedset.Depset$DepsetLibrary",
        "packages.SelectorList$SelectLibrary");
    var attr = functions("fields", "starlarkbuildapi.StarlarkAttrModuleApi");
    Files.writeString(out.resolve("bazel_bzl.txt"),
        globals + "types { name: \"attr\"\n" + attr + "}\n");
    Files.writeString(out.resolve("bazel_module.txt"),
        functions("values", "bazel.bzlmod.ModuleFileGlobals"));
  }

  // Reflection order varies across JVMs. Sort functions, preserve parameter order.
  static String functions(String field, String... classes) throws ReflectiveOperationException {
    var entries = new TreeMap<String, String>();
    for (String suffix : classes) {
      var type = Class.forName("com.google.devtools.build.lib." + suffix, false,
          BazelApi.class.getClassLoader());
      for (Method method : type.getDeclaredMethods()) {
        var api = method.getAnnotation(StarlarkMethod.class);
        if (api == null || !api.documented() || api.structField()
            || !enabled(api.enableOnlyWithFlag(), api.disableWithFlag())) {
          continue;
        }
        var value = new StringBuilder(field + " { name: " + quote(api.name()) + " callable {\n");
        // Only ship a plain-text summary. Bazel's HTML links are site-relative.
        String summary = api.doc().replaceAll("</?p>|<br/?>", " ")
            .replaceAll("<[^>]+>", "").replace("&ndash;", "–").strip()
            .replaceAll("\\s+", " ").split("(?<=\\.) ", 2)[0];
        value.append("doc: ").append(quote(summary)).append('\n');
        // Sky renders / and * in the label but skips them when computing
        // the active parameter. Bazel stores variadic arguments separately.
        var positionalOnly = new StringBuilder();
        var ordinary = new StringBuilder();
        var keywordOnly = new StringBuilder();
        var args = api.parameters();
        for (int i = 0; i < args.length; i++) {
          var p = args[i];
          if (!p.documented() || p.name().startsWith("_")
              || !enabled(p.enableOnlyWithFlag(), p.disableWithFlag())) {
            continue;
          }
          var types = new ArrayList<String>();
          for (var allowed : p.allowedTypes()) {
            addType(types, allowed.type());
          }
          if (p.allowedTypes().length == 0) {
            addType(types, method.getParameterTypes()[i]);
          }
          var group = !p.positional() ? keywordOnly : p.named() ? ordinary : positionalOnly;
          group.append("params { name: ").append(quote(p.name()))
              .append(" type: ")
              .append(quote(types.contains("unknown") ? "" : String.join(" | ", types)))
              .append(" default_value: ").append(quote(p.defaultValue()))
              .append(" is_mandatory: ").append(p.defaultValue().isEmpty()).append(" }\n");
        }
        if (!positionalOnly.isEmpty()) {
          value.append(positionalOnly).append("params { name: \"/\" }\n");
        }
        value.append(ordinary);
        if (!api.extraPositionals().name().isEmpty() && api.extraPositionals().documented()) {
          extra(value, api.extraPositionals(), "is_star_arg");
        } else if (!keywordOnly.isEmpty()) {
          value.append("params { name: \"*\" }\n");
        }
        value.append(keywordOnly);
        extra(value, api.extraKeywords(), "is_star_star_arg");
        value.append("} }\n");
        if (entries.put(api.name(), value.toString()) != null) {
          throw new IllegalStateException("Duplicate API " + api.name());
        }
      }
    }
    if (entries.isEmpty()) {
      throw new IllegalStateException("No documented " + field);
    }
    return String.join("", entries.values());
  }

  static boolean enabled(String enable, String disable) {
    var defaults = StarlarkSemantics.DEFAULT;
    return (enable.isEmpty() || defaults.getBool(enable))
        && (disable.isEmpty() || !defaults.getBool(disable));
  }

  static void extra(StringBuilder out, Param p, String flag) {
    if (!p.name().isEmpty() && p.documented()) {
      out.append("params { name: ").append(quote(p.name())).append(" ")
          .append(flag).append(": true }\n");
    }
  }

  // Avoid showing Java implementation names or narrowing an unknown union.
  static void addType(List<String> types, Class<?> cls) {
    String type = switch (cls.getSimpleName()) {
      case "String" -> "string";
      case "NoneType" -> "None";
      case "Boolean", "boolean" -> "bool";
      case "StarlarkInt", "int" -> "int";
      case "Sequence" -> "sequence";
      case "Dict" -> "dict";
      case "StarlarkFunction", "StarlarkCallable" -> "function";
      case "Label" -> "Label";
      case "UnboundMarker" -> "";
      default -> "unknown";
    };
    if (!type.isEmpty() && !types.contains(type)) {
      types.add(type);
    }
  }

  static String quote(String text) {
    return "\"" + TextFormat.escapeBytes(ByteString.copyFromUtf8(text)) + "\"";
  }
}

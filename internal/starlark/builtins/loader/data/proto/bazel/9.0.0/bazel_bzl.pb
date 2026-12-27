
ü!
attr¶
bool"ù

*

configurablebool"unbound

defaultbool"False

docstring | None"None

	mandatorybool"False)Creates a schema for a boolean attribute.π
int"±

*

configurablebool"unbound

defaultint"0

docstring | None"None

	mandatorybool"False

valuessequence"[]*Creates a schema for an integer attribute.œ
int_list"¬

	mandatorybool"False

allow_emptybool"True

*

configurablebool"unbound

defaultsequence"[]

docstring | None"None2Creates a schema for a list-of-integers attribute.∆
label"º

*

configurablebool"unbound

default"None

docstring | None"None


executablebool"False
+
allow_filesbool | sequence | None"None

allow_single_file"None

	mandatorybool"False

skip_validationsbool"False

	providerssequence"[]
$
for_dependency_resolution"unbound
$
allow_rulessequence | None"None

cfg"None

aspectssequence"[]

flagssequence"[]'Creates a schema for a label attribute.í
label_keyed_string_dict"ˆ

allow_emptybool"True

*

configurablebool"unbound

defaultdict | function"{}

docstring | None"None
+
allow_filesbool | sequence | None"None
$
allow_rulessequence | None"None

	providerssequence"[]
$
for_dependency_resolution"unbound

flagssequence"[]

	mandatorybool"False

skip_validationsbool"False

cfg"None

aspectssequence"[]mCreates a schema for an attribute holding a dictionary, where the keys are labels and the values are strings.Ã

label_list"Ω

allow_emptybool"True

*

configurablebool"unbound
"
defaultsequence | function"[]

docstring | None"None
+
allow_filesbool | sequence | None"None
$
allow_rulessequence | None"None

	providerssequence"[]
$
for_dependency_resolution"unbound

flagssequence"[]

	mandatorybool"False

skip_validationsbool"False

cfg"None

aspectssequence"[]0Creates a schema for a list-of-labels attribute.á
label_list_dict"Û

allow_emptybool"True

*

configurablebool"unbound

defaultdict"{}

docstring | None"None
+
allow_filesbool | sequence | None"None
$
allow_rulessequence | None"None

	providerssequence"[]
$
for_dependency_resolution"unbound

flagssequence"[]

	mandatorybool"False

skip_validationsbool"False

cfg"None

aspectssequence"[]uCreates a schema for an attribute holding a dictionary, where the keys are strings and the values are list of labels.x
output"n

*

docstring | None"None

	mandatorybool"False1Creates a schema for an output (label) attribute.ô
output_list"â

allow_emptybool"True

*

docstring | None"None

	mandatorybool"False1Creates a schema for a list-of-outputs attribute.∂
string"´

*

configurablebool"unbound

default"''

docstring | None"None

	mandatorybool"False

valuessequence"[](Creates a schema for a string attribute.˙
string_dict"Í

allow_emptybool"True

*

configurablebool"unbound

defaultdict"{}

docstring | None"None

	mandatorybool"False^Creates a schema for an attribute holding a dictionary, where the keys and values are strings.˜
string_keyed_label_dict"€

allow_emptybool"True

*

configurablebool"unbound

defaultdict | function"{}

docstring | None"None
+
allow_filesbool | sequence | None"None
$
allow_rulessequence | None"None

	providerssequence"[]
$
for_dependency_resolution"unbound

flagssequence"[]

	mandatorybool"False

cfg"None

aspectssequence"[]sCreates a schema for an attribute whose value is a dictionary where the keys are strings and the values are labels.«
string_list"∑

	mandatorybool"False

allow_emptybool"True

*

configurablebool"unbound

default"[]

docstring | None"None1Creates a schema for a list-of-strings attribute.ò
string_list_dict"É

allow_emptybool"True

*

configurablebool"unbound

defaultdict"{}

docstring | None"None

	mandatorybool"FalsewCreates a schema for an attribute holding a dictionary, where the keys are strings and the values are lists of strings.†
Label"ñ

inputstring | Label(

/tConverts a label string into a Label object, in the context of the package where the calling .bzl source file lives.ê
analysis_test_transition"t

*

settingsdict(YCreates a configuration transition to be applied on an analysis-test rule's dependencies.‚
aspect"◊

implementationfunction(
'
attr_aspectssequence | function"[]
-
toolchains_aspectssequence | function"[]

attrsdict"{}
"
required_providerssequence"[]
)
required_aspect_providerssequence"[]

providessequence"[]

requiressequence"[]
.
propagation_predicatefunction | None"None

	fragmentssequence"[]

host_fragmentssequence"[]


toolchainssequence"[]

docstring | None"None

*
(
apply_to_generating_rulesbool"False
$
exec_compatible_withsequence"[]
 
exec_groupsdict | None"None

subrulessequence"[]Creates a new aspect.Ü
configuration_field"o

fragmentstring(

namestring(EReferences a late-bound default value for an attribute of type label.Ñ
depset"z

directsequence | None"None

orderstring"	"default"

*
#

transitivesequence | None"NoneCreates a depset.‘

exec_group"≈

*


toolchainssequence"[]
$
exec_compatible_withsequence"[]|Creates an execution group which can be used to create actions for a specific execution platform during rule implementation.Ø
exec_transition"õ

*

implementationfunction(

inputssequence(

outputssequence(IA specialized version of transition() used to define the exec transition.ô
macro"è

*

implementationfunction(

attrsdict"{}

inherit_attrs"None

	finalizerbool"False

docstring | None"NoneâDefines a symbolic macro, which may be called in BUILD files or macros (legacy or symbolic) to define targets ‚Äì possibly multiple ones.˚
materializer_rule"Â

*

implementationfunction(

attrsdict"{}

docstring | None"None

allow_real_depsbool"FalseqCreates a new materializer rule, which can be called from a BUILD file or a macro to create materializer targets.„
module_extension"Œ

implementationfunction(

*

tag_classesdict"{}

docstring | None"None

environsequence"[]

os_dependentbool"False

arch_dependentbool"FalseCreates a new module extension.ë
provider"Ñ

docstring | None"None

*
&
fieldssequence | dict | None"None

initfunction | None"NoneDefines a provider symbol.ÿ
repository_rule"ƒ

implementationfunction(

*

attrsdict | None"None

localbool"False

environsequence"[]

	configurebool"False

docstring | None"NoneCreates a new repository rule.À
rule"¬

implementationfunction(

*

testbool"unbound

attrsdict"{}
'
outputsdict | None | function"None


executablebool"unbound
!
output_to_genfilesbool"False

	fragmentssequence"[]

host_fragmentssequence"[]


toolchainssequence"[]

docstring | None"None

providessequence"[]
)
dependency_resolution_rulebool"False
$
exec_compatible_withsequence"[]

analysis_testbool"False

build_setting"None

cfg"None
 
exec_groupsdict | None"None

initializer"None

parent"None
0

extendablebool | Label | string | None"None

subrulessequence"[]WCreates a new rule, which can be called from a BUILD file or a macro to create targets.Ö
select"{

xdict(

/

no_match_errorstring"''Iselect() is the helper function that makes a rule attribute configurable.^
struct"T


kwargs8FCreates an immutable struct using the keyword arguments as attributes.º
subrule"∞

*

implementationfunction(

attrsdict"{}


toolchainssequence"[]

	fragmentssequence"[]

subrulessequence"[]'Constructs a new instance of a subrule.–
	tag_class"¬

attrsdict"{}

*

docstring | None"NoneãCreates a new tag_class object, which defines an attribute schema for a class of tags, which are data objects usable by a module extension.¡

transition"≤

*

implementationfunction(

inputssequence(

outputssequence(`A transition that reads a set of input build settings and writes a set of output build settings.h

visibility"Z
	
value(

/HSets the load visibility of the .bzl module currently being initialized.
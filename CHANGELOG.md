# Changelog

What changed for a program that uses this module, and what to do about it. Before
1.0 a minor version may change behaviour; every such change is listed here.

## v0.4.0 (draft, not released)

Matches `voqalize-agent-sdk` 0.18.0, as v0.3.0 does. This version closes gaps in
how Go types are declared to a model and read from it. Most programs need no
change. **Read "Check before you upgrade" if** a type you give the SDK has a
`default`, `default_factory`, `limits` or `jsonschema:"-"` tag, or a
`JSONSchemaEnum` method.

### New

- **Field tags for what pydantic's `Field(...)` says:** `default:"1"`,
  `default_factory:"[]"`, `limits:"ge=1,le=20"`, and `jsonschema:"-"` for a field
  the brain sets and no sender fills. Schemas declare them; app events and tool
  arguments are read by them. See `voqalize.JSONSchema`.
- **`JSONSchemaFieldDescriptions()`**: descriptions computed by a method, for
  example from a list of brands.
- **`voice.Tool.Param` and `voice.FlatParams`**: what a tool's parameter is called
  on Gemini, or the argument type's fields as the parameters.
- **`voice.EmptyModel`**: an argument type with no fields that is still a model.
- **`ForgetUnfinalized(s)`** on `GeminiBrain`, `OpenAIBrain` and `VoiceCore`: call
  it in `OnSessionStart` when a redial goes on with the brain of the socket that
  dropped. The words of the old socket stay in the context, and the finalizes of
  the two sockets are kept apart.
- **`//voqalize:nodoc`** in a type's doc comment keeps its comments out of the
  file `voqalize types` writes.

### Check before you upgrade

Found when the program builds a tool, an event set or a schema:

- **Existing `default`, `default_factory` and `limits` tags are now obeyed.** If
  they were there for another library, an argument or event field may now be
  optional, take a value when it is left out, or refuse one.
  *Do:* search your argument, event and action types for these tags. Remove the
  ones the SDK should not obey, or give the SDK a type of its own.
- **One of these tags that the SDK cannot read is an error**, for example
  `default:"a,b"` on a `[]string`, `default:"5s"` on a `time.Duration`, or
  `limits:"cpu"`. `JSONSchema` and `NewAppEvents` return it and `voice.NewTool`
  panics. A tool's *result* type is never refused for its tags.
  *Do:* the same.
- **A tag that nearly has one of these names is an error too:** `defualt`,
  `Default`, `limit:"ge=1"`. Other tags (`validate`, `gorm`, `envDefault`,
  `limit:"10"`) are not looked at.
  *Do:* correct the name.
- **`voice.NewTool` panics when a result type holds what JSON cannot**: a channel,
  a func, a complex number. Before, every turn with that tool failed on Gemini,
  and OpenAI was sent Go's print of the value.
  *Do:* return a type without that field, or tag it `json:"-"`.

Seen in what is read:

- **App events refuse a value outside a closed set.** A field whose type has a
  `JSONSchemaEnum` method now takes only its values, as tool arguments did, also
  as a map's key. Before, any value of the underlying type was read. The empty
  string is outside the set too, unless you list it, even for an `omitempty` field.
  The refused event is logged ("app event did not fit") and `Parse` returns false.
  *Do:* check that your page sends only listed values, and leaves the field out
  rather than sending `""`. To accept one more value, add it to the list.
- **`jsonschema:"-"` now hides a field.** Before, "-" was its description. The
  field is in no schema, and no sender can fill it: an event or an action
  argument that carries it is refused, another argument type ignores it.
  *Do:* write a description instead if the sender should fill the field.
- **A struct's own field wins over an embedded one with the same JSON name**, as in
  `encoding/json` and in the schema, which always said so. Before, the first one
  declared was filled. When two embedded structs have the name at the same depth,
  neither is filled, and an event that sends it is refused.
  *Do:* nothing if the names differ. Otherwise read the outer field, or rename one.

Seen in what is sent to the model (a prompt cache starts afresh once, and exact
comparisons in your tests need new text):

- **OpenAI: enum fields are declared as Python declares a `Literal`.** The title is
  the field's ("Sort By"), not the type's ("SortKey"), an optional one has a title,
  and some keys come in another order. The values and the meaning are the same.
- **OpenAI and Gemini: an enum with one value is `"const": "x"`**, not
  `"enum": ["x"]`.
- **OpenAI, Gemini and `JSONSchema`: a map keyed by an enum says so**
  (`propertyNames`).
- **Gemini: what the methods of an argument type say** (`JSONSchemaDescription`,
  `JSONSchemaEnum`) **is asked for each time `NewTool` is called**, as on OpenAI.
  Before, the first answer was kept for the life of the process.
  *Do:* build the tool once if the text must stay the same.

Seen in `voqalize types`:

- **A field with a `default` or `default_factory` tag is optional (`name?:`) in a
  type only events reach.** An action always sends it, so there it stays required.
  *Do:* generate the file again. TypeScript that reads such a field of an event it
  built may need to allow `undefined`.
- Descriptions still come from doc comments only. The `jsonschema` tag and
  `JSONSchemaDescription` are for the model and are never written to the file, which
  ships in your web page.

### Fixed

- A tool argument whose enum type has its own `MarshalText` and `UnmarshalText`
  is read. Before, every value was refused.
- On Gemini, a tool whose result type holds two types of one name is declared.
  Before, every turn with that tool failed.

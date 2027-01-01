# Changelog

What changed for a program that uses this module, and what to do about it. Before
1.0 a minor version may change behaviour; every such change is listed here.

## v0.5.0

Matches `voqalize-agent-sdk` 0.19.0. No change is needed in your code.

### Changed

- **`OpenAIBrain`: an answer the model writes twice is spoken once.** A response
  can hold more than one message, and OpenAI labels each: `commentary` on the way
  to the answer, `final_answer` for the answer. `gpt-6-luna` often writes its
  answer as both, in the same words or nearly, and the caller heard both. Now
  commentary is spoken only when no other message follows it in the response.
  - A line the model says ahead of a tool call is still spoken ahead of it. The
    two now go out when the response ends, a moment after the call is written.
  - An answer is never held back, and neither is a message with no label, as
    other servers and older models write them.
  - Commentary left out is not kept in the conversation. A DEBUG line says so.
- **`OpenAIBrain`: two answers in one response have a space between them** when
  the model wrote none.
- **`OpenAIBrain`: a message goes back to the model with its label**, as OpenAI
  asks: without one, a line said ahead of a call can be read as a finished answer.
- The error for an end-of-turn patience that is out of range names the right
  default.

## v0.4.1

### Fixed

- **`GeminiBrain`: a request after a tool call could be refused by Gemini** (400,
  `required oneof field 'data' must have one initialized field`). A stream often
  ends with an empty text; it was kept in the context and sent back as a part with
  nothing in it. Such parts are no longer kept. No change is needed in your code.

## v0.4.0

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
- **`voice.NewTool` panics when no value of the result type can be sent as JSON**:
  a channel, a func, a complex number, or a struct with such a field, even one with
  `omitempty`, which leaves out no func. Before, every turn with that tool failed
  on Gemini, and an OpenAI model read Go's print of the value (`{1 <nil>}`) as the
  result. A type that can be sent is not refused: one with its own `MarshalJSON`,
  or one that holds a func below a pointer, a slice or a map, or in an `omitzero`
  field. What cannot be declared in it is declared as anything (`{}`).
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
  neither is filled, and an event that sends it is refused. So it is with two
  fields of one struct that have one name, which `go vet` reports: they were never
  in the schema or in what is sent, but the first one was filled, and required.
  *Do:* nothing if the names differ. Otherwise read the outer field, or rename one.
- **An app event's field of an enum of bools takes `true` and 1, not the text
  `"true"`**, as a Python `Enum` does.
  *Do:* send the bool.
- **A struct type with a `JSONSchemaEnum` method is read as any struct in a tool's
  arguments.** Its values were never declared to the model, and Python has no such
  set. Before, a call with a value outside them was refused.
  *Do:* check the value in the tool.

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
- **Gemini: a result type's `default` and `limits` tags are in the declaration of
  what the tool returns**, and a field with a default is not among the required
  ones, as in Python. The value that is sent is not changed.
- **Gemini: a result type that reaches itself no longer says
  `"additionalProperties": false`**, as no other result type did.
- **Gemini: a result type that writes its own JSON or text is declared as that**:
  a `time.Time` is a date-time, a type with `MarshalJSON` is anything (`{}`). Before,
  its Go fields were declared, if it had any.

Seen in `voqalize types`:

- **A field with a `default` or `default_factory` tag is optional (`name?:`) in a
  type only events reach.** An action always sends it, so there it stays required.
  *Do:* generate the file again. TypeScript that reads such a field of an event it
  built may need to allow `undefined`.
- **A field tagged `jsonschema:"-"` is not in the type of an event**, nor in a type
  only events reach, as Python leaves out a `computed_field`. In a type that both an
  event and an action reach it is optional.
  *Do:* generate the file again.
- Descriptions still come from doc comments only. The `jsonschema` tag and
  `JSONSchemaDescription` are for the model and are never written to the file, which
  ships in your web page.

### Fixed

- A tool argument whose enum type has its own `MarshalText` and `UnmarshalText`
  is read. Before, every value was refused.
- On Gemini, a tool whose result type holds two types of one name is declared.
  Before, every turn with that tool failed.
- A description method (`JSONSchemaDescription`, `JSONSchemaFieldDescriptions`) or
  `EventName` that a type has from an embedded pointer is read. Before, `JSONSchema`,
  `NewTool` and `NewAppEvents` crashed on the nil pointer.
- `voqalize stage gen --go`: `ReadRequest` has the description Python's has, which
  the model reads. *Do:* generate the file again.

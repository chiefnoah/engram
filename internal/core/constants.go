package core

// Default limits and tuning knobs for one memory namespace.
const (
	DefaultWakeLines  = 96
	DefaultEntryChars = 280
	MaxEntryChars     = 280
	DefaultPartChars  = 20000
	DefaultPartLines  = 500
	RawMax            = 16

	CoverSearchSteps = 60
	MaxNamespaceLen  = 256
	MaxPatternLen    = 1024
	DateLayout       = "2006-01-02"
	DateLen          = 10

	KnobWakeLines  = "WAKE_LINES"
	KnobEntryChars = "ENTRY_CHARS"
	KnobPartChars  = "PART_CHARS"
	KnobPartLines  = "PART_LINES"
)

// knobMeta describes one configurable namespace knob.
type knobMeta struct {
	name        string
	defaultVal  int
	description string
}

// knobOrder fixes the display order of configuration knobs.
var knobOrder = []knobMeta{
	{
		name:        KnobWakeLines,
		defaultVal:  DefaultWakeLines,
		description: "the memory context: how many lines wake prints",
	},
	{
		name:        KnobEntryChars,
		defaultVal:  DefaultEntryChars,
		description: "the longest one memory can be, in bytes",
	},
	{
		name:        KnobPartChars,
		defaultVal:  DefaultPartChars,
		description: "output paging: largest part, in bytes",
	},
	{
		name:        KnobPartLines,
		defaultVal:  DefaultPartLines,
		description: "output paging: largest part, in lines",
	},
}

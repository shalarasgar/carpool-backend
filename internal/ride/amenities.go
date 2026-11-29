package ride

// Amenities are the structured comfort options of a trip. Empty means "unspecified".
type Amenities struct {
	AirConditioning string
	AudioSystem     string
	MusicPolicy     string
	SmokingPolicy   string
	PetsPolicy      string
	LuggageSize     string
	ChildSeat       string
	Conversation    string
}

var amenityValues = map[string]map[string]bool{
	"air_conditioning": {"yes": true, "no": true},
	"audio_system":     {"yes": true, "no": true},
	"music_policy":     {"allowed": true, "none": true, "driver_decides": true},
	"smoking_policy":   {"allowed": true, "prohibited": true},
	"pets_policy":      {"allowed": true, "not_allowed": true},
	"luggage_size":     {"none": true, "small": true, "medium": true, "large": true},
	"child_seat":       {"yes": true, "no": true},
	"conversation":     {"friendly": true, "quiet": true, "no_preference": true},
}

// Unspecified is the stored value of an option the driver left empty.
const Unspecified = "unspecified"

func (a *Amenities) fields() []struct {
	name string
	ptr  *string
} {
	return []struct {
		name string
		ptr  *string
	}{
		{"air_conditioning", &a.AirConditioning}, {"audio_system", &a.AudioSystem},
		{"music_policy", &a.MusicPolicy}, {"smoking_policy", &a.SmokingPolicy},
		{"pets_policy", &a.PetsPolicy}, {"luggage_size", &a.LuggageSize},
		{"child_seat", &a.ChildSeat}, {"conversation", &a.Conversation},
	}
}

// Normalize maps empty options to "unspecified" and rejects unknown values.
func (a *Amenities) Normalize() error {
	for _, f := range a.fields() {
		if *f.ptr == "" {
			*f.ptr = Unspecified
			continue
		}
		if *f.ptr != Unspecified && !amenityValues[f.name][*f.ptr] {
			return invalid(f.name, "unsupported")
		}
	}
	return nil
}

// LuggageRank orders luggage sizes for "at least this size" filters.
func LuggageRank(size string) int {
	switch size {
	case "small":
		return 1
	case "medium":
		return 2
	case "large":
		return 3
	default:
		return 0
	}
}

// ValidLuggage reports whether a booking luggage value is known.
func ValidLuggage(v string) bool {
	return v == "" || v == Unspecified || amenityValues["luggage_size"][v]
}

package wizard

import (
	"os"
	"path/filepath"
	"strings"
)

// MongoTag returns the image tag of the MongoDB container in compose.yaml, ""
// if there is none.
func MongoTag(compose []byte) string {
	doc, err := readCompose(compose)
	if err != nil {
		return ""
	}
	service, ok := doc.Services[serviceMongo]
	if !ok {
		return ""
	}

	image := service.Image
	if at := strings.Index(image, "@"); at >= 0 {
		image = image[:at]
	}
	colon := strings.LastIndex(image, ":")
	if colon <= strings.LastIndex(image, "/") || colon == len(image)-1 {
		return ""
	}
	return image[colon+1:]
}

// legacyMongoTag is what wizards installed that didn't store the tag.
const legacyMongoTag = "8"

// findMongoTag sets MongoTag to the installed one: another version could refuse
// the database, or change it without the checks of an update.
func (o *Options) findMongoTag() {
	if data, err := os.ReadFile(filepath.Join(o.DataDir, composeFile)); err == nil {
		if tag := MongoTag(data); tag != "" {
			o.MongoTag = tag
		}
	}
	if o.MongoTag == "" && hasDatabase(o.DataDir) {
		o.MongoTag = legacyMongoTag
	}
	// 9 and 9.5 aren't the same as 9.0: going back to it would be a downgrade.
	if o.MongoTag == defaultMongoTag || strings.HasPrefix(o.MongoTag, defaultMongoTag+".") || strings.HasPrefix(o.MongoTag, defaultMongoTag+"-") {
		o.MongoTag = ""
	}
}

// RunsTag tells whether a server of this version belongs to the image tag. It
// compares as many numbers as the tag has: 8 is any 8.x, 8.2 isn't 8.3.
func RunsTag(tag, version string) bool {
	tag, _, _ = strings.Cut(tag, "-") // 8.2-noble
	want, got := strings.Split(tag, "."), strings.Split(version, ".")
	if len(want) > len(got) {
		return false
	}
	for i, number := range want {
		digits := leadingDigits(got[i])
		if number == "" || number != leadingDigits(number) || number != digits {
			return false
		}
	}
	return true
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

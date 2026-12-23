package wizard

import "strings"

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

// SameMajor compares the major versions of two image tags.
func SameMajor(a, b string) bool {
	aMajor := leadingDigits(a)
	bMajor := leadingDigits(b)
	return aMajor != "" && aMajor == bMajor
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

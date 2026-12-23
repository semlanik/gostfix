package wizard

import (
	"fmt"
	"regexp"
)

// mongoSteps has the next image tag for every release series that can be updated.
// MongoDB refuses to start with data of any other version: 8.2 to 9.0 and 7.0 to
// 8.3 don't work. Every way has to end at defaultMongoTag.
var mongoSteps = map[string]string{
	"7.0": "8.0",
	"8.0": "9.0",
	"8.2": "8.3",
	"8.3": "9.0",
}

// MongoPath returns the image tags that lead from a release series of MongoDB,
// for example "8.3", to the one of new installations. It is empty if there is
// nothing to do.
func MongoPath(series string) ([]string, error) {
	if series == defaultMongoTag {
		return nil, nil
	}

	var path []string
	for current := series; ; {
		next, ok := mongoSteps[current]
		if !ok {
			return nil, fmt.Errorf("unknown MongoDB release series %q", series)
		}
		path = append(path, next)
		if next == defaultMongoTag {
			return path, nil
		}
		current = next
	}
}

var mongoImagePattern = regexp.MustCompile(`^(?:mongo|library/mongo|docker\.io/library/mongo):([0-9][A-Za-z0-9_.-]*)$`)

// MongoImageTag returns the image tag of the MongoDB container in compose.yaml
// if it is exactly the official image, without a digest or a variable.
func MongoImageTag(compose []byte) (string, bool) {
	doc, err := readCompose(compose)
	if err != nil {
		return "", false
	}

	matches := mongoImagePattern.FindStringSubmatch(doc.Services[serviceMongo].Image)
	if matches == nil {
		return "", false
	}
	return matches[1], true
}

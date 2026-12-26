package util

func RemoveElement(slice []uint64, value uint64) []uint64 {
	result := []uint64{}

	for _, item := range slice {
		if item != value {
			result = append(result, item)
		}
	}

	return result
}

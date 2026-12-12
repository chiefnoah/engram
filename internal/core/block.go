package core

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Block represents an aligned half-open memory range [Lo, Hi).
type Block struct {
	Lo int
	Hi int
}

// Size returns the number of raw memories covered by the block.
func (b Block) Size() int {
	return b.Hi - b.Lo
}

// String formats the block as inclusive "<lo>-<hi>".
func (b Block) String() string {
	return fmt.Sprintf("%d-%d", b.Lo, b.Hi-1)
}

// ParseBlock parses an inclusive "<lo>-<hi>" string into an aligned power-of-two block.
func ParseBlock(raw string) (Block, error) {
	parts := strings.Split(raw, "-")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Block{}, newErr(ErrInvalid, "'%s' is not a block id. Copy it from the prompt.", raw)
	}

	lo, errLo := parseNonNegInt(parts[0])
	hiInc, errHi := parseNonNegInt(parts[1])
	if errLo != nil || errHi != nil {
		return Block{}, newErr(ErrInvalid, "'%s' is not a block id. Copy it from the prompt.", raw)
	}

	hi := hiInc + 1
	size := hi - lo
	if size < 2 || size&(size-1) != 0 || lo%size != 0 {
		return Block{}, newErr(ErrInvalid, "%s is not a block. Copy the id printed by wake, like 16-31.", raw)
	}

	return Block{Lo: lo, Hi: hi}, nil
}

func parseNonNegInt(s string) (int, error) {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("non-digit")
		}
	}

	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("out of range")
	}

	return v, nil
}

// coverAlpha tiles [0, total) with aligned power-of-two blocks.
// It keeps a block whole when its size is at most alpha times its age.
func coverAlpha(total int, alpha float64) []Block {
	root := 1
	for root < total {
		root *= 2
	}

	out := make([]Block, 0, 64)
	stack := []Block{{Lo: 0, Hi: root}}

	for len(stack) > 0 {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if top.Lo >= total {
			continue
		}

		size := top.Hi - top.Lo
		if size > 1 && (top.Hi > total || float64(size) > alpha*float64(total-top.Lo)) {
			mid := (top.Lo + top.Hi) / 2
			stack = append(stack, Block{Lo: mid, Hi: top.Hi}, Block{Lo: top.Lo, Hi: mid})
			continue
		}

		out = append(out, top)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Lo != out[j].Lo {
			return out[i].Lo < out[j].Lo
		}
		return out[i].Hi < out[j].Hi
	})

	return out
}

// Cover selects at most budget aligned power-of-two blocks spanning [0, total).
// Recent memories stay raw while older memories collapse into larger summary blocks.
func Cover(total, budget int) []Block {
	if total <= 0 || budget <= 0 {
		return nil
	}

	if total <= budget {
		out := make([]Block, total)
		for i := 0; i < total; i++ {
			out[i] = Block{Lo: i, Hi: i + 1}
		}
		return out
	}

	lo, hi := 0.0, 1.0
	for i := 0; i < CoverSearchSteps; i++ {
		mid := (lo + hi) / 2
		if len(coverAlpha(total, mid)) > budget {
			lo = mid
		} else {
			hi = mid
		}
	}

	out := coverAlpha(total, hi)

	// Spend unused budget on the rightmost block of size > 1 for maximum recent detail.
	for len(out) < budget {
		splitIdx := -1
		for i := len(out) - 1; i >= 0; i-- {
			if out[i].Size() > 1 {
				splitIdx = i
				break
			}
		}

		if splitIdx < 0 {
			break
		}

		b := out[splitIdx]
		mid := (b.Lo + b.Hi) / 2
		out = append(out, Block{})
		copy(out[splitIdx+2:], out[splitIdx+1:])
		out[splitIdx] = Block{Lo: b.Lo, Hi: mid}
		out[splitIdx+1] = Block{Lo: mid, Hi: b.Hi}
	}

	return out
}

// Pending lists buildable blocks missing from levelCounts, smallest size first.
// A limit <= 0 returns all pending blocks.
func Pending(levelCounts map[int]int, total, limit int) []Block {
	var todo []Block

	for size := 2; size <= total; size *= 2 {
		have := levelCounts[size]
		need := total / size

		for k := have; k < need; k++ {
			todo = append(todo, Block{Lo: k * size, Hi: (k + 1) * size})
			if limit > 0 && len(todo) >= limit {
				return todo
			}
		}
	}

	return todo
}

// PendingCount returns how many blocks Pending yields at snapshot total.
func PendingCount(levelCounts map[int]int, total int) int {
	n := 0

	for size := 2; size <= total; size *= 2 {
		diff := total/size - levelCounts[size]
		if diff > 0 {
			n += diff
		}
	}

	return n
}

// Paginate splits lines into parts that obey partLines and partChars byte caps.
func Paginate(lines []string, partLines, partChars int) [][]string {
	var parts [][]string
	var cur []string
	size := 0

	for _, line := range lines {
		n := len(line) + 1
		if len(cur) > 0 && (len(cur) >= partLines || size+n > partChars) {
			parts = append(parts, cur)
			cur = nil
			size = 0
		}

		cur = append(cur, line)
		size += n
	}

	if len(cur) > 0 {
		parts = append(parts, cur)
	}

	return parts
}

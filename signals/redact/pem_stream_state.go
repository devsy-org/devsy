package redact

import "bytes"

const (
	pemCapTag  = " [private key block passed 64 KiB: later lines are not masked as a block]"
	pemOpenTag = " [unterminated private key block]"
)

type pemLineRole uint8

const (
	pemOrdinary pemLineRole = iota
	pemBeginLineRole
	pemBodyLine
	pemEndLineRole
	pemLFTail
)

type pemLine struct {
	role pemLineRole
	end  int
}

type pemStreamState struct {
	label      string
	body       int64
	open       bool
	lastCR     bool
	lineEnded  bool
	capPending bool
}

func (p *pemStreamState) startLine(text string, delimiter byte) {
	tail := p.lastCR && text == "" && delimiter == '\n'
	if p.open && p.body >= streamLineLimit && !tail {
		p.setBlock("", false)
		p.capPending = true
	}
}

func (p *pemStreamState) setBlock(label string, open bool) {
	p.label, p.open, p.body = label, open, 0
}

func (p *pemStreamState) takeCapMarker() bool {
	pending := p.capPending
	p.capPending = false
	return pending
}

type pemLongLine struct {
	raw  pemRoll
	json pemJSONRoll
}

func (l *pemLongLine) feed(piece string) string {
	offset := l.raw.offset
	l.raw.feed(piece)
	l.json.feed(piece, l.raw.end)
	if l.raw.end == 0 {
		return ""
	}
	return piece[max(0, l.raw.end-offset):]
}

func (l *pemLongLine) result() *pemRoll {
	l.raw.finishLabel()
	if decoded := l.json.preferred(l.raw); decoded != nil {
		return decoded
	}
	return &l.raw
}

func (p *pemStreamState) roll() pemRoll {
	return pemRoll{open: p.open, label: p.label, m: newPEMMatcher(p.open, p.label)}
}

func (p *pemStreamState) rollLongLine() *pemLongLine {
	return &pemLongLine{raw: p.roll(), json: newPEMJSONRoll(p.roll())}
}

func (p *pemStreamState) finish(
	line []byte,
	length int64,
	delimiter byte,
	long *pemLongLine,
) pemLine {
	tail := p.lastCR && length == 1 && delimiter == '\n'
	p.lastCR, p.lineEnded = delimiter == '\r', delimiter != 0
	if p.open && tail {
		// Count the LF only when the CR was on a body line, not the BEGIN line.
		if p.body > 0 {
			p.body++
		}
		return pemLine{role: pemLFTail}
	}
	if p.open {
		p.body += length
	}
	if long != nil {
		return p.finishRolledLine(long)
	}
	return p.finishShort(line)
}

func (p *pemStreamState) finishRolledLine(long *pemLongLine) pemLine {
	wasOpen := p.open
	roll := long.result()
	line := p.finishLong(roll)
	if wasOpen && roll == &long.raw && roll.closed {
		line.end = roll.end
	}
	return line
}

func (p *pemStreamState) finishLong(roll *pemRoll) pemLine {
	if p.open {
		if roll.closed {
			p.setBlock(roll.label, roll.open)
		}
		return pemLine{role: pemBodyLine}
	}
	if roll.open {
		p.setBlock(roll.label, true)
		return pemLine{role: pemBeginLineRole}
	}
	return pemLine{}
}

func (p *pemStreamState) finishShort(line []byte) pemLine {
	prior := *p
	pem, rawEnd := p.finishRaw(line)
	if bytes.IndexByte(line, '\\') < 0 {
		return pem
	}
	decoded := newPEMJSONRoll(prior.roll())
	decoded.feed(string(line), rawEnd)
	raw := pemRoll{open: p.open, label: p.label, closed: pem.role == pemEndLineRole}
	if roll := decoded.preferred(raw); roll != nil {
		*p = prior
		// The decoded END offset does not index the source bytes.
		return p.finishLong(roll)
	}
	return pem
}

func (p *pemStreamState) finishRaw(line []byte) (pemLine, int) {
	if !bytes.Contains(line, []byte("----")) {
		if p.open {
			return pemLine{role: pemBodyLine}, 0
		}
		return pemLine{}, 0
	}
	text := string(line)
	if !p.open {
		if label, open := pemOpenIn(text); open {
			p.setBlock(label, true)
			return pemLine{role: pemBeginLineRole}, 0
		}
		return pemLine{}, 0
	}
	end, rawEnd, closed := pemEndOffsets(text, 0, p.label)
	if !closed {
		return pemLine{role: pemBodyLine}, 0
	}
	p.setBlock(pemOpenIn(text[end:]))
	return pemLine{role: pemEndLineRole, end: end}, rawEnd
}

func (p *pemStreamState) flushMarker(mask string) string {
	if !p.open {
		return ""
	}
	tag := pemOpenTag
	if p.body >= streamLineLimit {
		tag = pemCapTag
	}
	if p.lineEnded {
		return mask + tag + "\n"
	}
	return "\n" + mask + tag
}

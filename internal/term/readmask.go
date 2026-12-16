// Shared masked-input plumbing: ReadMasked reads one line with
// terminal echo suppressed through the platform disableEcho (linux
// TCGETS/TCSETS alone — the factory's interactive surface runs on
// Linux, native or WSL2).
package term

import "os"

// ReadMasked reads one line from f with terminal echo disabled whenever
// f is a real TTY: the characters typed at the prompt — an API key in
// the one consumer — never reach the screen. A non-TTY f (pipe, regular
// file, captured test input) cannot echo anything, so it takes the
// plain read. While echo is actually suppressed the newline of the
// Enter the line discipline consumed is emitted afterwards, so the
// cursor always lands on a fresh line; the restore always runs, even at
// a read error. End of input ends the line: the partial bytes are the
// answer, io.EOF is not surfaced. The result is a single \n (any \r of
// a CRLF pair drops) untrimmed — shape validation is the caller's job,
// next to that of every other key source.
func ReadMasked(f *os.File) (string, error) {
	restore, ok, err := disableEcho(f)
	if err != nil {
		return "", err
	}
	line, err := readLineTerminated(f)
	if ok && restore != nil {
		restore()
		if _, werr := f.WriteString("\n"); werr != nil && err == nil {
			err = werr
		}
	}
	return line, err
}

// readLineTerminated is the single-byte loop both prompt paths share:
// the line ends at its \n terminator, dropping any \r of a CRLF pair; a
// clean EOF ends the line without error. Byte-at-a-time keeps the
// buffer exactly the answer — no echo path, no copy elsewhere.
func readLineTerminated(f *os.File) (string, error) {
	b := make([]byte, 0, 64)
	one := make([]byte, 1)
	for {
		n, err := f.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				return string(b), nil
			}
			if one[0] != '\r' {
				b = append(b, one[0])
			}
		}
		if err != nil {
			return string(b), nil
		}
	}
}

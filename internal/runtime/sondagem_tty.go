package runtime

import (
	"bytes"
	"sync"
)

// tipoSondagemTTY classifica as sondagens de capacidade de terminal emitidas pelo agente filho
// cuja resposta do emulador (hc) precisa retornar pelo PTY interno. Qualquer digitação livre
// (texto, Enter, teclas comuns) nunca corresponde a uma sondagem e é sempre descartada.
type tipoSondagemTTY int

const (
	sondagemNenhuma   tipoSondagemTTY = iota
	sondagemOSC7501                   // ESC ] 7501 ; ? (BEL|ST)
	sondagemOSCColor                  // ESC ] (10|11|12) ; ? (BEL|ST)
	sondagemDECRPM                    // ESC [ ? <n> $ p  ->  ESC [ ? <n> ; <m> $ y
	sondagemKitty                     // ESC [ ? u        ->  ESC [ ? <n> u
	sondagemDA1                       // ESC [ c / 0c     ->  ESC [ ? ... c
	sondagemDA2                       // ESC [ > c / >0c  ->  ESC [ > ... c
	sondagemDSR                       // ESC [ 5n / 6n    ->  ESC [ ... R / 0n
	sondagemXTVersion                 // ESC [ > q / >0q  ->  ESC P > | ... ST
	numTiposSondagem
)

const (
	maxPendPorTipo     = 32
	maxSeqSondagemByte = 512
)

// filtroSondagemTTY correlaciona sondagens de terminal emitidas pelo filho (saída) com
// respostas de terminal devolvidas pelo emulador pai (entrada), suportando fragmentação
// arbitrária em ambos os sentidos e descartando integralmente qualquer digitação livre.
type filtroSondagemTTY struct {
	mu        sync.Mutex
	pendentes [numTiposSondagem]int

	// Estado incremental para leitura da saída do filho (detecção de queries).
	outBuf []byte
	outSt  int // 0=normal, 1=ESC, 2=CSI, 3=OSC, 4=OSC_ESC

	// Estado incremental para leitura da entrada do TTY pai (filtragem de replies).
	inBuf []byte
	inSt  int // 0=normal, 1=ESC, 2=CSI, 3=OSC, 4=OSC_ESC, 5=DCS, 6=DCS_ESC
}

func novoFiltroSondagemTTY() *filtroSondagemTTY {
	return &filtroSondagemTTY{}
}

func (f *filtroSondagemTTY) registrarPendenteLocked(t tipoSondagemTTY) {
	if t <= sondagemNenhuma || t >= numTiposSondagem {
		return
	}
	if f.pendentes[t] < maxPendPorTipo {
		f.pendentes[t]++
	}
}

func (f *filtroSondagemTTY) consumirPendenteLocked(t tipoSondagemTTY) bool {
	if t <= sondagemNenhuma || t >= numTiposSondagem {
		return false
	}
	if f.pendentes[t] <= 0 {
		return false
	}
	f.pendentes[t]--
	return true
}

// ObservarSaidaFilho inspeciona chunks brutos emitidos pelo processo filho (PTY_sink -> hc)
// e registra as sondagens de terminal pendentes, preservando estado entre chunks fragmentados.
func (f *filtroSondagemTTY) ObservarSaidaFilho(b []byte) {
	if f == nil || len(b) == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range b {
		switch f.outSt {
		case 0: // normal
			if c == 0x1b {
				f.outBuf = append(f.outBuf[:0], c)
				f.outSt = 1
			}
		case 1: // após ESC
			switch c {
			case '[':
				f.outBuf = append(f.outBuf, c)
				f.outSt = 2
			case ']':
				f.outBuf = append(f.outBuf, c)
				f.outSt = 3
			case 0x1b:
				f.outBuf = append(f.outBuf[:0], c)
				f.outSt = 1
			default:
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
			}
		case 2: // CSI: ESC [ ... final(0x40..0x7e)
			f.outBuf = append(f.outBuf, c)
			if len(f.outBuf) > maxSeqSondagemByte {
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
				continue
			}
			if c >= 0x40 && c <= 0x7e {
				if t := classificarQueryCSI(f.outBuf); t != sondagemNenhuma {
					f.registrarPendenteLocked(t)
				}
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
			} else if c == 0x1b {
				f.outBuf = append(f.outBuf[:0], c)
				f.outSt = 1
			}
		case 3: // OSC: ESC ] ... (BEL | ST)
			f.outBuf = append(f.outBuf, c)
			if len(f.outBuf) > maxSeqSondagemByte {
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
				continue
			}
			if c == 0x07 {
				if t := classificarQueryOSC(f.outBuf); t != sondagemNenhuma {
					f.registrarPendenteLocked(t)
				}
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
			} else if c == 0x1b {
				f.outSt = 4
			}
		case 4: // OSC após ESC (esperando '\' para ST)
			if c == '\\' {
				f.outBuf = append(f.outBuf, c)
				if t := classificarQueryOSC(f.outBuf); t != sondagemNenhuma {
					f.registrarPendenteLocked(t)
				}
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
			} else if c == '[' {
				f.outBuf = append(f.outBuf[:0], 0x1b, c)
				f.outSt = 2
			} else if c == ']' {
				f.outBuf = append(f.outBuf[:0], 0x1b, c)
				f.outSt = 3
			} else {
				f.outBuf = f.outBuf[:0]
				f.outSt = 0
			}
		}
	}
}

// FiltrarEntradaPai recebe bytes vindos do TTY pai (hc -> receptor) e devolve exclusivamente
// as respostas completas que correspondem a uma sondagem pendente registrada por ObservarSaidaFilho.
// Todo texto livre, Enter, tecla comum ou resposta sem sondagem pendente é descartado.
func (f *filtroSondagemTTY) FiltrarEntradaPai(b []byte) []byte {
	if f == nil || len(b) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var permitido []byte
	for _, c := range b {
		switch f.inSt {
		case 0: // normal: descarta qualquer byte livre até encontrar ESC
			if c == 0x1b {
				f.inBuf = append(f.inBuf[:0], c)
				f.inSt = 1
			}
		case 1: // após ESC
			switch c {
			case '[':
				f.inBuf = append(f.inBuf, c)
				f.inSt = 2
			case ']':
				f.inBuf = append(f.inBuf, c)
				f.inSt = 3
			case 'P':
				f.inBuf = append(f.inBuf, c)
				f.inSt = 5
			case 0x1b:
				f.inBuf = append(f.inBuf[:0], c)
				f.inSt = 1
			default:
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			}
		case 2: // CSI reply
			f.inBuf = append(f.inBuf, c)
			if len(f.inBuf) > maxSeqSondagemByte {
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
				continue
			}
			if c >= 0x40 && c <= 0x7e {
				if t := classificarReplyCSI(f.inBuf); t != sondagemNenhuma && f.consumirPendenteLocked(t) {
					permitido = append(permitido, f.inBuf...)
				}
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			} else if c == 0x1b {
				f.inBuf = append(f.inBuf[:0], c)
				f.inSt = 1
			}
		case 3: // OSC reply
			f.inBuf = append(f.inBuf, c)
			if len(f.inBuf) > maxSeqSondagemByte {
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
				continue
			}
			if c == 0x07 {
				if t := classificarReplyOSC(f.inBuf); t != sondagemNenhuma && f.consumirPendenteLocked(t) {
					permitido = append(permitido, f.inBuf...)
				}
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			} else if c == 0x1b {
				f.inSt = 4
			}
		case 4: // OSC após ESC
			if c == '\\' {
				f.inBuf = append(f.inBuf, c)
				if t := classificarReplyOSC(f.inBuf); t != sondagemNenhuma && f.consumirPendenteLocked(t) {
					permitido = append(permitido, f.inBuf...)
				}
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			} else if c == '[' {
				f.inBuf = append(f.inBuf[:0], 0x1b, c)
				f.inSt = 2
			} else if c == ']' {
				f.inBuf = append(f.inBuf[:0], 0x1b, c)
				f.inSt = 3
			} else if c == 'P' {
				f.inBuf = append(f.inBuf[:0], 0x1b, c)
				f.inSt = 5
			} else {
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			}
		case 5: // DCS reply (XTVERSION: ESC P > | ... ST)
			f.inBuf = append(f.inBuf, c)
			if len(f.inBuf) > maxSeqSondagemByte {
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
				continue
			}
			if c == 0x1b {
				f.inSt = 6
			}
		case 6: // DCS após ESC
			if c == '\\' {
				f.inBuf = append(f.inBuf, c)
				if classificarReplyDCS(f.inBuf) == sondagemXTVersion && f.consumirPendenteLocked(sondagemXTVersion) {
					permitido = append(permitido, f.inBuf...)
				}
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			} else {
				f.inBuf = f.inBuf[:0]
				f.inSt = 0
			}
		}
	}
	return permitido
}

func corpoOSC(seq []byte) []byte {
	if len(seq) < 3 || seq[0] != 0x1b || seq[1] != ']' {
		return nil
	}
	if seq[len(seq)-1] == 0x07 {
		return seq[2 : len(seq)-1]
	}
	if len(seq) >= 4 && seq[len(seq)-2] == 0x1b && seq[len(seq)-1] == '\\' {
		return seq[2 : len(seq)-2]
	}
	return nil
}

func classificarQueryOSC(seq []byte) tipoSondagemTTY {
	body := corpoOSC(seq)
	if len(body) == 0 {
		return sondagemNenhuma
	}
	switch string(body) {
	case "7501;?":
		return sondagemOSC7501
	case "10;?", "11;?", "12;?":
		return sondagemOSCColor
	default:
		return sondagemNenhuma
	}
}

func classificarReplyOSC(seq []byte) tipoSondagemTTY {
	body := corpoOSC(seq)
	if len(body) == 0 {
		return sondagemNenhuma
	}
	if bytes.HasPrefix(body, []byte("7501;?:")) || bytes.Equal(body, []byte("7501;?")) {
		return sondagemOSC7501
	}
	if bytes.HasPrefix(body, []byte("10;rgb:")) || bytes.HasPrefix(body, []byte("11;rgb:")) || bytes.HasPrefix(body, []byte("12;rgb:")) {
		return sondagemOSCColor
	}
	return sondagemNenhuma
}

func soDigitos(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func soDigitosEPontoVirgula(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if (c < '0' || c > '9') && c != ';' {
			return false
		}
	}
	return true
}

func classificarQueryCSI(seq []byte) tipoSondagemTTY {
	if len(seq) < 3 || seq[0] != 0x1b || seq[1] != '[' {
		return sondagemNenhuma
	}
	params := seq[2 : len(seq)-1]
	final := seq[len(seq)-1]
	switch final {
	case 'p':
		// DECRQM: ESC [ ? <digits> $ p
		if len(params) >= 3 && params[0] == '?' && params[len(params)-1] == '$' && soDigitos(params[1:len(params)-1]) {
			return sondagemDECRPM
		}
	case 'u':
		// Kitty keyboard query: ESC [ ? u
		if bytes.Equal(params, []byte("?")) {
			return sondagemKitty
		}
	case 'c':
		if len(params) == 0 || bytes.Equal(params, []byte("0")) {
			return sondagemDA1
		}
		if bytes.Equal(params, []byte(">")) || bytes.Equal(params, []byte(">0")) {
			return sondagemDA2
		}
	case 'n':
		if bytes.Equal(params, []byte("5")) || bytes.Equal(params, []byte("6")) {
			return sondagemDSR
		}
	case 'q':
		if bytes.Equal(params, []byte(">")) || bytes.Equal(params, []byte(">0")) {
			return sondagemXTVersion
		}
	}
	return sondagemNenhuma
}

func classificarReplyCSI(seq []byte) tipoSondagemTTY {
	if len(seq) < 3 || seq[0] != 0x1b || seq[1] != '[' {
		return sondagemNenhuma
	}
	params := seq[2 : len(seq)-1]
	final := seq[len(seq)-1]
	switch final {
	case 'y':
		// DECRPM: ESC [ ? <digits> ; <digits> $ y
		if len(params) >= 5 && params[0] == '?' && params[len(params)-1] == '$' {
			inner := params[1 : len(params)-1]
			i := bytes.IndexByte(inner, ';')
			if i > 0 && i < len(inner)-1 && soDigitos(inner[:i]) && soDigitos(inner[i+1:]) {
				return sondagemDECRPM
			}
		}
	case 'u':
		// Kitty keyboard reply: ESC [ ? <digits> u
		if len(params) >= 2 && params[0] == '?' && soDigitos(params[1:]) {
			return sondagemKitty
		}
	case 'c':
		// DA1 reply: ESC [ ? <digits;...> c
		if len(params) >= 2 && params[0] == '?' && soDigitosEPontoVirgula(params[1:]) {
			return sondagemDA1
		}
		// DA2 reply: ESC [ > <digits;...> c
		if len(params) >= 2 && params[0] == '>' && soDigitosEPontoVirgula(params[1:]) {
			return sondagemDA2
		}
	case 'R':
		// CPR reply: ESC [ <row> ; <col> R
		i := bytes.IndexByte(params, ';')
		if i > 0 && i < len(params)-1 && soDigitos(params[:i]) && soDigitos(params[i+1:]) {
			return sondagemDSR
		}
	case 'n':
		// DSR status reply: ESC [ 0 n
		if bytes.Equal(params, []byte("0")) {
			return sondagemDSR
		}
	}
	return sondagemNenhuma
}

func classificarReplyDCS(seq []byte) tipoSondagemTTY {
	// XTVERSION reply: ESC P > | <texto> ESC \
	if len(seq) >= 6 && seq[0] == 0x1b && seq[1] == 'P' && seq[2] == '>' && seq[3] == '|' &&
		seq[len(seq)-2] == 0x1b && seq[len(seq)-1] == '\\' {
		return sondagemXTVersion
	}
	return sondagemNenhuma
}

package consumo

import (
	"crypto/sha256"
	"encoding/hex"
)

// HashTextoOpaco calcula SHA-256 hexadecimal minúsculo (64 chars) para identidades opacas.
func HashTextoOpaco(partes ...string) string {
	h := sha256.New()
	for i, p := range partes {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))
}

type registroLeitura struct {
	saidaHash string
	epoch     int
}

// DetectorRepeticao identifica leituras repetidas sem mudança observada usando hashes apenas em memória.
// Qualquer mutação confirmada ou incerta avança o epoch, evitando falsos positivos após alterações.
type DetectorRepeticao struct {
	epoch   int
	ultimas map[string]registroLeitura
}

func NovoDetectorRepeticao() *DetectorRepeticao {
	return &DetectorRepeticao{ultimas: map[string]registroLeitura{}}
}

// RegistrarMutacao avança o epoch após escrita, edição ou comando shell de efeito mutante/incerto.
func (d *DetectorRepeticao) RegistrarMutacao() {
	d.epoch++
}

// RegistrarLeitura verifica se (ferramenta, alvo) já foi lido no mesmo epoch com exatamente o mesmo conteúdo.
// Os hashes ficam exclusivamente em memória e nunca são persistidos.
func (d *DetectorRepeticao) RegistrarLeitura(ferramenta, alvoRaw, saidaRaw string) bool {
	if alvoRaw == "" || saidaRaw == "" {
		return false
	}
	alvoHash := HashTextoOpaco(ferramenta, alvoRaw)
	saidaHash := HashTextoOpaco(saidaRaw)
	if prev, ok := d.ultimas[alvoHash]; ok && prev.epoch == d.epoch && prev.saidaHash == saidaHash {
		return true
	}
	d.ultimas[alvoHash] = registroLeitura{saidaHash: saidaHash, epoch: d.epoch}
	return false
}

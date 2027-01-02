package enriquecer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/api"
	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/output"
)

type chaveIntegDaemon struct {
	integracao string
	resultado  string
}

type acumuladorIntegDaemon struct {
	chamadas int64
	somaSeg  float64
	buckets  []int64
}

// TelemetriaDaemon acumula em memória erros por subsistema e latências de chamadas locais
// do `orq daemon` e envia deltas idempotentes por (instancia_uid, seq) em modo best-effort.
type TelemetriaDaemon struct {
	InstanciaUID string
	Versao       string
	IniciadoEm   time.Time

	mu             sync.Mutex
	seq            int64
	bootEnviado    bool
	desativado     bool
	erros          map[string]int64
	integracoes    map[chaveIntegDaemon]*acumuladorIntegDaemon
	ultimoPendente *central.ReporteTelemetriaDaemon
}

// NovaTelemetriaDaemon inicializa um coletor de telemetria com instancia_uid único.
func NovaTelemetriaDaemon(versao string) *TelemetriaDaemon {
	var b [16]byte
	_, _ = rand.Read(b[:])
	uid := hex.EncodeToString(b[:])
	if uid == "" {
		uid = fmt.Sprintf("d-%d", time.Now().UTC().UnixNano())
	}
	return &TelemetriaDaemon{
		InstanciaUID: uid,
		Versao:       strings.TrimSpace(versao),
		IniciadoEm:   time.Now().UTC(),
		erros:        map[string]int64{},
		integracoes:  map[chaveIntegDaemon]*acumuladorIntegDaemon{},
	}
}

// RegistrarErro contabiliza um erro no subsistema informado.
func (t *TelemetriaDaemon) RegistrarErro(subsistema string) {
	if t == nil {
		return
	}
	sub := strings.ToLower(strings.TrimSpace(subsistema))
	if sub == "" {
		return
	}
	t.mu.Lock()
	if !t.desativado {
		t.erros[sub]++
	}
	t.mu.Unlock()
}

// RegistrarIntegracao contabiliza uma chamada local (herdr, hc, gitlab, github, taiga).
func (t *TelemetriaDaemon) RegistrarIntegracao(integracao string, ok bool, duracao time.Duration) {
	if t == nil {
		return
	}
	nome := strings.ToLower(strings.TrimSpace(integracao))
	switch nome {
	case "glab":
		nome = "gitlab"
	case "gh":
		nome = "github"
	case "herdr-core":
		nome = "hc"
	}
	switch nome {
	case "gitlab", "github", "taiga", "herdr", "hc":
	default:
		return
	}
	res := "ok"
	if !ok {
		res = "erro"
	}
	seg := duracao.Seconds()
	if seg < 0 {
		seg = 0
	}
	ch := chaveIntegDaemon{integracao: nome, resultado: res}
	numBuckets := len(central.BucketsIntegracaoSegundos) + 1

	t.mu.Lock()
	if !t.desativado {
		a := t.integracoes[ch]
		if a == nil {
			a = &acumuladorIntegDaemon{buckets: make([]int64, numBuckets)}
			t.integracoes[ch] = a
		}
		a.chamadas++
		a.somaSeg += seg
		idx := len(central.BucketsIntegracaoSegundos)
		for i, lim := range central.BucketsIntegracaoSegundos {
			if seg <= lim {
				idx = i
				break
			}
		}
		a.buckets[idx]++
	}
	t.mu.Unlock()
}

// EnviarPendente envia o registro da instância e o delta acumulado em modo best-effort.
// Em falha de rede, mantém o mesmo seq para retry idempotente; se o servidor não suporta
// API v31 (operacao_incompativel_versao), desativa silenciosamente para não gerar ruído.
func (t *TelemetriaDaemon) EnviarPendente(ctx context.Context, st api.Central) {
	if t == nil || st == nil {
		return
	}
	var payload *central.ReporteTelemetriaDaemon

	t.mu.Lock()
	if t.desativado {
		t.mu.Unlock()
		return
	}
	if t.ultimoPendente != nil {
		copia := *t.ultimoPendente
		payload = &copia
	} else if !t.bootEnviado || len(t.erros) > 0 || len(t.integracoes) > 0 {
		var seq int64
		if len(t.erros) > 0 || len(t.integracoes) > 0 {
			t.seq++
			seq = t.seq
		}
		erros := make(map[string]int64, len(t.erros))
		for k, v := range t.erros {
			erros[k] = v
		}
		integs := make([]central.DeltaIntegracaoDaemon, 0, len(t.integracoes))
		for ch, a := range t.integracoes {
			b := make([]int64, len(a.buckets))
			copy(b, a.buckets)
			integs = append(integs, central.DeltaIntegracaoDaemon{
				Integracao:   ch.integracao,
				Resultado:    ch.resultado,
				Chamadas:     a.chamadas,
				SomaSegundos: a.somaSeg,
				Buckets:      b,
			})
		}
		r := central.ReporteTelemetriaDaemon{
			InstanciaUID: t.InstanciaUID,
			Seq:          seq,
			Versao:       t.Versao,
			IniciadoEm:   t.IniciadoEm.Format(time.RFC3339),
			ReportadoEm:  time.Now().UTC().Format(time.RFC3339),
			Erros:        erros,
			Integracoes:  integs,
		}
		t.erros = map[string]int64{}
		t.integracoes = map[chaveIntegDaemon]*acumuladorIntegDaemon{}
		t.ultimoPendente = &r
		copia := r
		payload = &copia
	}
	t.mu.Unlock()

	if payload == nil {
		return
	}

	rCtx, cancelar := context.WithTimeout(ctx, 5*time.Second)
	err := st.ReportarTelemetriaDaemon(rCtx, *payload)
	cancelar()

	t.mu.Lock()
	defer t.mu.Unlock()
	if err == nil {
		t.bootEnviado = true
		t.ultimoPendente = nil
		return
	}
	code := output.AsError(err).Code
	if code == "operacao_incompativel_versao" || code == "nao_encontrado" {
		// Servidor anterior à API v31: degrada silenciosamente sem acumular memória.
		t.desativado = true
		t.ultimoPendente = nil
		t.erros = map[string]int64{}
		t.integracoes = map[chaveIntegDaemon]*acumuladorIntegDaemon{}
	}
}

func subsistemaDeChave(chave string) string {
	switch strings.ToLower(strings.TrimSpace(chave)) {
	case "herdr", "nomes", "socket":
		return "herdr"
	case "pendencias":
		return "pendencias"
	case "ci":
		return "ci"
	case "limpeza":
		return "limpeza"
	case "specs", "leitura-specs":
		return "specs"
	case "acompanhamento", "inatividade":
		return "acompanhamento"
	case "wakeup":
		return "wakeup"
	case "canal":
		return "canal"
	case "heartbeat":
		return "heartbeat"
	default:
		return "acompanhamento"
	}
}

func (d *Daemon) reportarTelemetria(ctx context.Context) {
	intervalo := valorDur(d.IntervaloRemoto, 15*time.Second)
	t := time.NewTicker(intervalo)
	defer t.Stop()
	// Reporte inicial (registra instancia_uid).
	if !d.suspenso() {
		d.Telemetria.EnviarPendente(ctx, d.E.St)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !d.suspenso() {
				d.Telemetria.EnviarPendente(ctx, d.E.St)
			}
		}
	}
}

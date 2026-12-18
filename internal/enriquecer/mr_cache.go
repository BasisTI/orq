package enriquecer

import (
	"context"
	"sync"
	"time"

	"github.com/BasisTI/orq/internal/central"
	"github.com/BasisTI/orq/internal/refs"
)

// limiteCacheDetalheMR limita o número de URLs guardadas no cache em memória de DetalheMR.
const limiteCacheDetalheMR = 512

type entradaDetalheMR struct {
	detalhe DetalheMR
	lidoEm  time.Time
	seq     uint64
}

type chamadaDetalheMR struct {
	pronto  chan struct{}
	detalhe DetalheMR
	err     error
}

// cacheDetalheMR compartilha DetalheMR em memória entre o enriquecedor de MR e a leitura de specs,
// coordenando chamadas simultâneas (singleflight) por URL normalizada e evitando que uma resposta
// antiga sobrescreva um estado mais novo ou terminal.
type cacheDetalheMR struct {
	mu       sync.Mutex
	entradas map[string]entradaDetalheMR
	emVoo    map[string]*chamadaDetalheMR
	seq      uint64
	// hookConsultaDetalhe substitui F.ConsultarMRDetalhe em testes de concorrência com barreiras.
	hookConsultaDetalhe func(context.Context, string) (DetalheMR, error)
}

func normalizarURLMR(rawURL string) string {
	if m, err := refs.ParseMR(rawURL); err == nil {
		return m.URL
	}
	return rawURL
}

// obterDetalheMR consulta a MR compartilhando o DetalheMR em memória por URL normalizada.
//   - forcar ignora o cache local (mas ainda coordena com chamada já em voo).
//   - aceitarTerminalSemTTL (usado por LeituraSpecs) reutiliza o Alvo de uma MR mesclada e o estado
//     fechada memorizado sem refazer ConsultarMRDetalhe a cada TTL; o enriquecedor de MR passa false
//     para preservar sua própria política de renovação.
func (e *Enriquecedor) obterDetalheMR(ctx context.Context, rawURL string, forcar, aceitarTerminalSemTTL bool) (DetalheMR, error) {
	chave := normalizarURLMR(rawURL)
	ttl := e.ttl(central.FonteMR)

	e.cacheMR.mu.Lock()
	if !forcar {
		if ent, ok := e.cacheMR.entradas[chave]; ok {
			if aceitarTerminalSemTTL && ((ent.detalhe.Estado == "mesclada" && ent.detalhe.Alvo != "") || ent.detalhe.Estado == "fechada") {
				e.cacheMR.mu.Unlock()
				return ent.detalhe, nil
			}
			if e.agora().Sub(ent.lidoEm) < ttl {
				e.cacheMR.mu.Unlock()
				return ent.detalhe, nil
			}
		}
	}
	if voo, ok := e.cacheMR.emVoo[chave]; ok {
		e.cacheMR.mu.Unlock()
		select {
		case <-voo.pronto:
			return voo.detalhe, voo.err
		case <-ctx.Done():
			return DetalheMR{}, ctx.Err()
		}
	}
	if e.cacheMR.emVoo == nil {
		e.cacheMR.emVoo = map[string]*chamadaDetalheMR{}
	}
	e.cacheMR.seq++
	seqInicio := e.cacheMR.seq
	voo := &chamadaDetalheMR{pronto: make(chan struct{})}
	e.cacheMR.emVoo[chave] = voo
	consultar := e.cacheMR.hookConsultaDetalhe
	e.cacheMR.mu.Unlock()

	if consultar == nil {
		consultar = e.F.ConsultarMRDetalhe
	}
	d, err := consultar(ctx, rawURL)

	e.cacheMR.mu.Lock()
	delete(e.cacheMR.emVoo, chave)
	if err == nil {
		if e.cacheMR.entradas == nil {
			e.cacheMR.entradas = map[string]entradaDetalheMR{}
		}
		ant, existe := e.cacheMR.entradas[chave]
		// Não regride estado já confirmado como mesclada nem sobrescreve resposta mais recente.
		descartar := existe && (ant.seq > seqInicio || (ant.detalhe.Estado == "mesclada" && d.Estado != "mesclada"))
		if !descartar {
			e.cacheMR.entradas[chave] = entradaDetalheMR{detalhe: d, lidoEm: e.agora(), seq: seqInicio}
			podarCacheDetalheMR(e.cacheMR.entradas)
		} else {
			d = ant.detalhe
		}
	}
	voo.detalhe, voo.err = d, err
	close(voo.pronto)
	e.cacheMR.mu.Unlock()

	return d, err
}

func podarCacheDetalheMR(entradas map[string]entradaDetalheMR) {
	for len(entradas) > limiteCacheDetalheMR {
		var maisAntiga string
		var menorTempo time.Time
		primeiro := true
		for k, v := range entradas {
			if primeiro || v.lidoEm.Before(menorTempo) {
				maisAntiga, menorTempo, primeiro = k, v.lidoEm, false
			}
		}
		delete(entradas, maisAntiga)
	}
}

// fechadaMR informa se a URL tem fechamento memorizado no cache local e quando ele foi observado.
func (e *Enriquecedor) fechadaMR(rawURL string) (time.Time, bool) {
	chave := normalizarURLMR(rawURL)
	e.cacheMR.mu.Lock()
	defer e.cacheMR.mu.Unlock()
	ent, ok := e.cacheMR.entradas[chave]
	if !ok || ent.detalhe.Estado != "fechada" {
		return time.Time{}, false
	}
	return ent.lidoEm, true
}

// invalidarFechadaMR descarta o fechamento memorizado localmente para a URL (quando a spec sai da
// fila ou quando outra evidência posterior em FonteMR confirma reabertura).
func (e *Enriquecedor) invalidarFechadaMR(rawURL string) {
	chave := normalizarURLMR(rawURL)
	e.cacheMR.mu.Lock()
	defer e.cacheMR.mu.Unlock()
	if ent, ok := e.cacheMR.entradas[chave]; ok && ent.detalhe.Estado == "fechada" {
		delete(e.cacheMR.entradas, chave)
	}
}

// consultarMR usa o detalhe compartilhado em memória para montar ValorMR sem duplicar
// ConsultarMRDetalhe com o ciclo de leitura das specs, mantendo intactas a consulta de situação
// (pipeline/aprovação) e a política do enriquecedor de MR.
func (e *Enriquecedor) consultarMR(ctx context.Context, rawURL string, forcar bool) (central.ValorMR, error) {
	d, err := e.obterDetalheMR(ctx, rawURL, forcar, false)
	if err != nil {
		return central.ValorMR{}, err
	}
	var situacaoErro *central.Erro
	if fj, err := forjaDe(rawURL); err == nil && fj.ferramenta == "gh" && d.Estado != "mesclada" && d.Estado != "fechada" {
		var errSit error
		d.Pipeline, d.Aprovacao, errSit = e.F.situacaoGitHub(ctx, fj)
		if errSit != nil {
			situacaoErro = comoFalha(errSit).cache()
		}
	}
	return central.ValorMR{Estado: d.Estado, WebURL: d.WebURL, Pipeline: d.Pipeline, Aprovacao: d.Aprovacao, SituacaoErro: situacaoErro}, nil
}

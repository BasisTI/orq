package worker

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// listarFilhosProc inspeciona processos descendentes diretos e indiretos de pidRaiz em /proc.
// Retorna slice vazio se /proc não estiver acessível ou se não houver filhos.
func listarFilhosProc(procRaiz string, pidRaiz int) []FilhoProcesso {
	if pidRaiz <= 0 {
		return []FilhoProcesso{}
	}
	if procRaiz == "" {
		procRaiz = "/proc"
	}
	entries, err := os.ReadDir(procRaiz)
	if err != nil {
		return []FilhoProcesso{}
	}

	type procEntry struct {
		pid  int
		ppid int
		nome string
	}
	porPPID := map[int][]procEntry{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		statBytes, err := os.ReadFile(filepath.Join(procRaiz, e.Name(), "stat"))
		if err != nil {
			continue
		}
		nome, ppid, ok := parseProcStat(string(statBytes))
		if !ok {
			continue
		}
		porPPID[ppid] = append(porPPID[ppid], procEntry{pid: pid, ppid: ppid, nome: nome})
	}

	var out []FilhoProcesso
	fila := []int{pidRaiz}
	visitados := map[int]bool{pidRaiz: true}
	for len(fila) > 0 {
		atual := fila[0]
		fila = fila[1:]
		for _, f := range porPPID[atual] {
			if visitados[f.pid] {
				continue
			}
			visitados[f.pid] = true
			out = append(out, FilhoProcesso{PID: f.pid, Nome: f.nome})
			fila = append(fila, f.pid)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	if out == nil {
		return []FilhoProcesso{}
	}
	return out
}

// parseProcStat extrai (comm, ppid) de /proc/<pid>/stat, tolerando parênteses no nome do processo.
func parseProcStat(s string) (string, int, bool) {
	i := strings.IndexByte(s, '(')
	j := strings.LastIndexByte(s, ')')
	if i < 0 || j <= i || j+2 >= len(s) {
		return "", 0, false
	}
	nome := strings.TrimSpace(s[i+1 : j])
	resto := strings.Fields(s[j+2:])
	// resto[0] é state, resto[1] é ppid.
	if len(resto) < 2 {
		return "", 0, false
	}
	ppid, err := strconv.Atoi(resto[1])
	if err != nil {
		return "", 0, false
	}
	return nome, ppid, true
}

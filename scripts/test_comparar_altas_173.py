import json
import os
import unittest
from copy import deepcopy
from pathlib import Path

from comparar_altas_173 import (
    ALTA,
    complemento,
    inventario,
    medir,
    motivo,
    papeis,
    selecionar,
    tabela,
)

MEDIDOR = os.environ.get("MEDIDOR_155")
BASE = Path(__file__).resolve().parents[1] / "docs/eficiencia"


def dados(n=1):
    ciclos = []
    for ref in range(n):
        ciclos.append(
            {
                "us": f"teste/{ref + 1}",
                "ciclo": 1,
                "perfil": ALTA,
                "estado": "done",
                "inicio": "2026-12-26T03:00:00Z",
                "fim": "2026-12-26T05:00:00Z",
                "prs": [1],
                "aprovadas": [1],
                "revisoes": [
                    {
                        "rodada": 1,
                        "resultado": "aprovada",
                        "atualizada_em": "2026-12-26T04:59:59Z",
                    }
                ],
                "medicao": {
                    "ciclo_completo": True,
                    "rodadas_codigo": 1,
                    "aprovada_final": True,
                    "aprovacao_parcial": False,
                },
                "metrica": {
                    "ciclo_completo": True,
                    "despachos_em_aberto": 0,
                    "revisoes_em_aberto": 0,
                    "bloqueios_em_aberto": 0,
                },
            }
        )
    return {
        "dono": "D",
        "ondas": {"468": {"dono": "D", "ciclos": ciclos}},
        "fechamento": "2026-12-26T06:00:00Z",
        "cli": "2026-12-26T02:00:00Z",
        "daemon": "2026-12-26T02:30:00Z",
        "servidor": "2026-12-25T02:00:00Z",
    }


class Selecao(unittest.TestCase):
    def test_corte(self):
        d = dados()
        c = d["ondas"]["468"]["ciclos"][0]
        for hora in ("23:30:00", "23:29:59"):
            c["planejamento"] = {"inicio": f"2026-12-25T{hora}-03:00"}
            corte, linhas = inventario(d)
            self.assertEqual(motivo(linhas[0], corte), "até o corte")
        d["cli"] = None
        self.assertIsNone(inventario(d)[0])
        c["inicio"] = "2026-12-26T04:00:00"
        with self.assertRaises(ValueError):
            inventario(d)

    def test_dono_transferencia_e_conflito(self):
        d = dados()
        d["ondas"]["469"] = {"dono": "X", "ciclos": []}
        with self.assertRaisesRegex(ValueError, "outro dono"):
            inventario(d)
        d["ondas"]["469"] = d["ondas"]["468"]
        with self.assertRaisesRegex(ValueError, "transferência"):
            inventario(d)
        del d["ondas"]["469"]
        r = d["ondas"]["468"]["ciclos"][0]["revisoes"]
        r.append(dict(r[0], resultado="devolvida"))
        with self.assertRaisesRegex(ValueError, "conflitantes"):
            inventario(d)

    def test_tamanho_empate_e_reabertura(self):
        for n in (0, 4, 5, 6):
            d = dados(n)
            ciclos = d["ondas"]["468"]["ciclos"]
            if ciclos:
                ciclos.append(dict(ciclos[0], ciclo=2))
            ciclos.reverse()
            corte, linhas = inventario(d)
            self.assertEqual(selecionar(linhas, corte), min(n, 5))
            self.assertEqual(
                [c["us"] for c in linhas if c["situacao"] == "selecionada"],
                [f"teste/{k + 1}" for k in range(min(n, 5))],
            )

    def test_exclusoes(self):
        corte, linhas = inventario(dados(7))
        for c, mudancas in zip(
            linhas,
            (
                {"estado": "exec"},
                {"baixa_administrativa": True},
                {"perfil": None},
                {"prs": [1, 2]},
                {"perfil": "media/roteiro"},
                {"metrica": {"ciclo_completo": False}},
                {"inicio": None, "primeiro": None},
            ),
        ):
            c.update(mudancas)
        self.assertEqual(selecionar(linhas, corte), 0)

    def test_extensoes_independentes(self):
        for classe in (True, False):
            for marcos in (True, False):
                d = dados()
                c = d["ondas"]["468"]["ciclos"][0]
                if classe:
                    del c["perfil"]
                    c["classificacao"] = {
                        "onda_id": 468,
                        "complexidade": "alta",
                        "fluxo": "antecipado",
                        "inicial": {
                            "onda_id": 468,
                            "complexidade": "media",
                            "fluxo": "roteiro",
                        },
                    }
                if marcos:
                    c["metrica"]["tempos_por_onda"] = [
                        {
                            "onda_id": 468,
                            "execucao": {"pares": 1, "segundos": 0},
                            "revisao": {"pares": 0, "estimativa_s": 50},
                        }
                    ]
                corte, linhas = inventario(d)
                self.assertIsNone(motivo(linhas[0], corte))
                self.assertEqual(
                    complemento(linhas[0]).get("tempos_s", {}),
                    {"execucao": 0} if marcos else {},
                )

    def test_troca(self):
        self.assertEqual(
            papeis({"execucoes": [[1, "b", None], [2, "a", "medium"]]}),
            ("a/medium + b/?", "?"),
        )


@unittest.skipUnless(MEDIDOR, "defina MEDIDOR_155 para integração offline")
class Integracao(unittest.TestCase):
    def test_correcao_retry_intervalos_e_aprovacao(self):
        corte, linhas = inventario(dados())
        c = linhas[0]
        c["prs"].append(2)
        c["revisoes"].extend(
            [
                {
                    "rodada": 1,
                    "resultado": "devolvida",
                    "causa_retorno": "ci",
                    "achados": {"bloqueante": 0, "serio": 0, "menor": 0},
                    "atualizada_em": "2026-12-26T04:59:58Z",
                },
                {
                    "rodada": 2,
                    "resultado": "aprovada",
                    "atualizada_em": "2026-12-26T04:59:59Z",
                },
            ]
        )
        c["revisoes"][0]["atualizada_em"] = "2026-12-26T04:00:00Z"
        c["intervalos"] = {"ci": [{"inicio": c["inicio"], "fim": c["fim"]}] * 2}
        medir(linhas, MEDIDOR)
        r = c["medicao"]
        self.assertEqual(r["tempos_s"]["ci_s"], 7200)
        self.assertEqual(r["rodadas_codigo"], 1)
        self.assertEqual(motivo(c, corte), "aprovação incompleta")
        self.assertIsNone(r["defeitos_pos_aprovacao"])

    def test_extrato(self):
        d = json.loads((BASE / "altas-173.json").read_text())

        def executar(d):
            corte, linhas = inventario(d)
            medir(linhas, MEDIDOR)
            return "\n".join(tabela(linhas, corte))

        s = executar(d)
        copia = deepcopy(d)
        for o in copia["ondas"].values():
            o["ciclos"].reverse()
        self.assertEqual(s, executar(copia))
        self.assertIn("457 referência|5/5|7, 8, 8, 9, 6|8|33|41/1", s)
        self.assertIn("468 Altas com done|6/6|3, 2, 2, 2, 2, 4|2|9|2/0", s)
        self.assertEqual(s.count("telemetria incompleta"), 6)
        self.assertIn("0/5", s)
        self.assertIn("parcial", s)

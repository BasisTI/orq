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
        self.assertTrue(
            (BASE / "comparacao-altas-173.md").read_text().endswith(s + "\n")
        )
        self.assertEqual(s.count("|selecionada|"), 5)
        self.assertIn("|orq/171 c1|12-26 05:15:02|alta/antecipado|excedente|", s)
        copia = deepcopy(d)
        for o in copia["ondas"].values():
            o["ciclos"].reverse()
        self.assertEqual(s, executar(copia))
        self.assertIn("457 referência|5/5|7, 8, 8, 9, 6|8|33|41/1", s)
        self.assertIn("Altas pós-corte aprovadas|6/6|3, 2, 2, 2, 2, 4|2|9|2/0", s)
        self.assertIn("454 Altas|4/5|2, 1, 6, 4|3|8|2/0|5/0/0", s)
        self.assertIn("5/5 · lista provisória", s)
        self.assertIn("Amostra|5/5|3, 2, 2, 2, 2|2|6|1/0|5/0/0", s)
        self.assertIn("orq/164 c1|12-25 18:09:04|?|classificação pendente", s)
        self.assertIn("2026-12-25T14:13:06+00:00", s)
        for duracao in (8532, 7582, 10538, 11103, 6614, 17670):
            self.assertIn(f"|{duracao}|", s)
        self.assertIn("parcial", s)

    def test_hipotese_e_ordem(self):
        d = dados(7)
        ciclos = d["ondas"]["468"]["ciclos"]
        for c in ciclos:
            c.update(
                defeitos_pos_aprovacao=0,
                pos_aprovacao_verificada=True,
                recorrencia_verificada=True,
            )
        ciclos[0].update(perfil="alta/direto", inicio="2026-12-26T02:00:00Z")
        ciclos[1].update(estado="exec", fim=None, inicio="2026-12-26T02:50:00Z")
        ciclos[2]["regressoes_extra"] = 1

        def consulta():
            corte, linhas = inventario(d)
            medir(linhas, MEDIDOR)
            return "\n".join(tabela(linhas, corte)), linhas

        s, linhas = consulta()
        self.assertIn("lista provisória", s)
        self.assertIn("alterar a seleção — teste/2 c1", s)
        self.assertNotIn("hipotese_suportada", s)
        self.assertEqual(linhas[2]["medicao"]["regressoes"], 1)
        self.assertEqual(linhas[2]["medicao"]["complexidade"], "alta")
        self.assertEqual(linhas[2]["medicao"]["fluxo"], "antecipado")
        ciclos[1].update(estado="done", fim="2026-12-26T05:00:00Z")
        ciclos[6]["defeitos_pos_aprovacao"] = 9
        self.assertIn("hipotese_suportada", consulta()[0])
        ciclos[2]["defeitos_pos_aprovacao"] = 1
        self.assertIn("hipotese_nao_suportada", consulta()[0])
        del ciclos[2]["defeitos_pos_aprovacao"]
        ciclos[2]["pos_aprovacao_verificada"] = False
        self.assertIn("inconclusiva", consulta()[0])

    def test_fuso_papeis_e_retry(self):
        d = dados(2)
        a, b = d["ondas"]["468"]["ciclos"]
        a["revisoes"][0].update(modelo="antigo", resultado="devolvida")
        a["revisoes"].append(
            dict(
                a["revisoes"][0],
                modelo="atual",
                atualizada_em="2026-12-26T02:00:00-03:00",
                resultado="aprovada",
            )
        )
        b["revisoes"][0].update(
            modelo="retry",
            resultado="devolvida",
            causa_retorno="ci",
            achados={"serio": 0},
        )
        corte, linhas = inventario(d)
        medir(linhas, MEDIDOR)
        self.assertTrue(linhas[0]["medicao"]["aprovada_final"])
        self.assertEqual(papeis(linhas[0])[1], "atual/?")
        s = "\n".join(tabela(linhas, corte))
        self.assertNotIn("retry", s)
        self.assertNotIn("antigo", s)
        self.assertNotIn("|1|0|0|", s)
        self.assertEqual(linhas[1]["medicao"]["rodadas_codigo"], 0)

    def test_cobertura(self):
        d = dados(5)
        d["ondas"]["468"]["ciclos"][0]["recorrencia_verificada"] = True
        corte, linhas = inventario(d)
        medir(linhas, MEDIDOR)
        self.assertIn("|0/0|1/0/4|", "\n".join(tabela(linhas, corte)))

    def test_relogios_marcos_171(self):
        d = dados()
        c = d["ondas"]["468"]["ciclos"][0]

        def marco(tipo, origem, observado, rodada):
            return {
                "tipo": tipo,
                "papel": "implementacao",
                "rodada": rodada,
                "referencia": f"res:{rodada}",
                "origem_em": f"2026-12-26T03:{origem}:00Z",
                "observado_em": f"2026-12-26T03:{observado}:00Z",
            }

        # O servidor preserva na resposta inclusive os marcos rejeitados.
        t = {
            "onda_id": 468,
            "execucao": {
                "pares": 0,
                "segundos": None,
                "estimativa_s": None,
                "lacunas": 2,
            },
            "marcos": [
                marco("despacho", "10", "05", 1),
                marco("relatorio_disponivel", "15", "16", 1),
                marco("despacho", "25", "26", 2),
                marco("relatorio_disponivel", "20", "26", 2),
            ],
        }
        c["metrica"]["tempos_por_onda"] = [t]
        corte, linhas = inventario(d)
        medir(linhas, MEDIDOR)
        self.assertIsNone(linhas[0]["medicao"]["tempos_s"]["execucao_s"])
        self.assertIn("execucao — 2 lacunas", "\n".join(tabela(linhas, corte)))
        self.assertEqual(linhas[0]["situacao"], "selecionada")

        t["marcos"].extend(
            [
                marco("despacho", "30", "31", 3),
                marco("relatorio_disponivel", "40", "41", 3),
            ]
        )
        t["execucao"].update(pares=1, segundos=600)
        extra = complemento(linhas[0])
        self.assertEqual(
            extra["intervalos"]["execucao"],
            [{"inicio": "2026-12-26T03:30:00Z", "fim": "2026-12-26T03:40:00Z"}],
        )
        medir(linhas, MEDIDOR)
        self.assertEqual(linhas[0]["medicao"]["tempos_s"]["execucao_s"], 600)
        t["marcos"][1]["observado_em"] = "2026-12-26T06:00:01Z"
        with self.assertRaisesRegex(ValueError, "posterior ao limite"):
            complemento(linhas[0])

    def test_transferencia_marcos(self):
        d = dados()
        d["ondas"]["473"] = {"dono": "D", "ciclos": []}
        c = d["ondas"]["468"]["ciclos"][0]
        c["classificacao"] = {
            "onda_id": 468,
            "complexidade": "alta",
            "fluxo": "antecipado",
            "registrado_em": "2026-12-26T02:58:00Z",
            "inicial": {"onda_id": 473, "complexidade": "media", "fluxo": "roteiro"},
        }
        c["planejamento"] = {
            "inicio": "2026-12-26T03:00:00Z",
            "fim": "2026-12-26T03:05:00Z",
        }

        def tempo(n, a, b):
            return {
                "onda_id": n,
                "planejamento": {"pares": 1, "segundos": 600},
                "marcos": [
                    {
                        "tipo": tipo,
                        "papel": "planejamento",
                        "rodada": 1,
                        "referencia": "p",
                        "observado_em": c["fim"],
                        "origem_em": f"2026-12-26T03:{minuto}:00Z",
                    }
                    for tipo, minuto in (("despacho", a), ("relatorio_disponivel", b))
                ],
            }

        c["metrica"]["tempos_por_onda"] = [
            tempo(473, "03", "13"),
            tempo(468, "10", "20"),
        ]
        _, linhas = inventario(d)
        medir(linhas, MEDIDOR)
        self.assertEqual(linhas[0]["medicao"]["tempos_s"]["planejamento_s"], 1200)
        c["metrica"]["tempos_por_onda"][0]["onda_id"] = 999
        with self.assertRaisesRegex(ValueError, "desconhecida"):
            medir(inventario(d)[1], MEDIDOR)


class Bordas(unittest.TestCase):
    def test_identidade(self):
        d = dados()
        onda = d["ondas"]["473"] = d["ondas"].pop("468")
        c = onda["ciclos"][0]
        c["us"] = "ORQ/001"
        self.assertEqual(inventario(d)[1][0]["us"], "orq/1")
        onda["ciclos"].append(dict(c, us="orq/1"))
        with self.assertRaisesRegex(ValueError, "repetido"):
            inventario(d)
        for incorreto in (
            dict(d, ondas={}),
            dict(d, dono=" "),
            dict(d, maquina="outra"),
            dict(d, cli=None, daemon="2026-12-26T00:00:00"),
        ):
            with self.assertRaises(ValueError):
                inventario(incorreto)

    def test_validacao(self):
        for alteracao in (
            {"ciclo": 0},
            {"prs": []},
            {
                "inicio": "2026-12-26T05:30:00Z",
                "planejamento": {"inicio": "2026-12-26T03:00:00Z"},
            },
            {
                "planejamento": {
                    "inicio": "2026-12-26T04:00:00Z",
                    "fim": "2026-12-26T03:00:00Z",
                }
            },
            {
                "classificacao": {
                    "onda_id": 468,
                    "complexidade": "alta",
                    "fluxo": "antecipado",
                    "registrado_em": "2026-12-26T03:10:00Z",
                }
            },
            {
                "classificacao": {
                    "onda_id": 999,
                    "complexidade": "alta",
                    "fluxo": "antecipado",
                }
            },
        ):
            d = dados()
            d["ondas"]["468"]["ciclos"][0].update(alteracao)
            with self.subTest(alteracao=alteracao), self.assertRaises(ValueError):
                inventario(d)
        for campo in ("registrada_em", "atualizada_em"):
            for t in ("2026-12-26T02:00:00", "2026-12-26T09:00:00Z"):
                d = dados()
                d["ondas"]["468"]["ciclos"][0]["revisoes"][0][campo] = t
                with self.assertRaises(ValueError):
                    inventario(d)

    def test_correcao_equivalente_e_pr_historica(self):
        d = dados()
        r = d["ondas"]["468"]["ciclos"][0]["revisoes"]
        r.append(dict(r[0], atualizada_em="2026-12-26T01:59:59-03:00"))
        self.assertEqual(len(inventario(d)[1][0]["revisoes"]), 1)
        r[1]["resultado"] = "devolvida"
        with self.assertRaisesRegex(ValueError, "conflitantes"):
            inventario(d)
        manifesto = json.loads((BASE / "altas-173.json").read_text())
        ciclos = [
            c for c in manifesto["ondas"]["454"]["ciclos"] if c["us"] == "orq/118"
        ]
        self.assertEqual(
            [(c["ciclo"], c["prs"], c["aprovadas"]) for c in ciclos],
            [(1, [1], [1]), (2, [1], [1])],
        )

    def test_trabalho_aberto(self):
        corte, linhas = inventario(dados())
        c = linhas[0]
        c["metrica"]["ciclo_completo"] = False
        self.assertIsNone(motivo(c, corte))
        for tipo in ("despachos", "revisoes", "bloqueios"):
            campo = tipo + "_em_aberto"
            c["metrica"][campo] = 1
            self.assertIsNotNone(motivo(c, corte))
            c["metrica"][campo] = 0

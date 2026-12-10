// JS próprio da web: nada mais que isto, sem dependência. O resto é do htmx e do servidor.
// 1) Abre os <details> ancestrais de location.hash (na carga e em hashchange) e rola até o alvo.
// 2) Faixa de abas: no celular rola a aba ativa para a vista (no espaço que a aba Pendências, presa à
//    direita, deixa livre) e marca data-esq/data-dir; as abas da spec (.spec-abas ul), que rolam em
//    qualquer largura e também chegam por htmx, ganham as mesmas marcas; no desktop
//    (quebra em linhas) conta quantas linhas visuais a barra ocupa e marca data-linhas em .abas
//    para ajustar scroll-margin-top das âncoras e o topo sticky da coluna lateral.
// 3) Envios de resposta: o hx-sync "queue all" do formulário guarda os pedidos presos ao elemento
//    original, e o htmx descarta o pedido que sai da fila com o elemento já fora da página. Por
//    isso, enquanto há envio em voo ou na fila, a página não troca o fragmento (filtro) nem
//    restaura o histórico (Voltar): os dois esperam o último envio terminar, e a página diz isso
//    (#espera, aria-busy). Cada formulário envia uma vez só e leva o que estava escolhido no
//    clique. Sair da página de vez (beforeunload) pede confirmação.
// 4) Envio que não chega ao servidor (rede caiu, aborto, timeout do formulário): o htmx só dá o
//    evento, então o .erro do próprio formulário diz que não foi possível confirmar o envio; o texto fica
//    e o formulário está solto para reenviar. Erro 4xx/5xx já chega pelo HX-Retarget, sem aviso aqui.
// 5) Pendência em edição: o /vivo (oob) não troca nem remove a pendência que tem formulário aberto
//    ou texto digitado. O item fica como está, marcado como desatualizado com um aviso dentro
//    dele e um selo no <summary> (visível com o item fechado); o que mudou (respondida, resolvida)
//    é aplicado quando a pessoa fecha o item sem texto digitado, pedindo um /vivo na hora (evento
//    vivo-agora), ou quando envia a resposta. A opção marcada sem texto não retém item fechado.
//    "Nenhuma pendência." acompanha a lista, com o item retido contando como item.
// 6) Copiar: o botão [data-copiar="<id>"] vem escondido do servidor e só aparece quando o navegador
//    tem área de transferência (contexto seguro). O clique copia o texto do elemento de id dado e
//    diz o resultado no botão e no role="status" ao lado; sem permissão, pede a cópia à mão.
(function () {
  'use strict';
  function copiar() {
    var TEMPO = 2500;
    function preparar(raiz) {
      if (!navigator.clipboard || !navigator.clipboard.writeText) return;
      (raiz || document).querySelectorAll('button[data-copiar][hidden]').forEach(function (b) { b.hidden = false; });
    }
    function dizer(b, texto, falhou) {
      var est = b.parentElement && b.parentElement.querySelector('.copiar-estado');
      if (!est) return;
      est.textContent = texto;
      est.toggleAttribute('data-falhou', !!falhou);
      clearTimeout(b._copiar);
      b._copiar = setTimeout(function () { est.textContent = ''; est.removeAttribute('data-falhou'); }, falhou ? 4 * TEMPO : TEMPO);
    }
    document.addEventListener('click', function (e) {
      var b = e.target && e.target.closest && e.target.closest('button[data-copiar]');
      if (!b) return;
      var alvo = document.getElementById(b.getAttribute('data-copiar'));
      if (!alvo) return;
      navigator.clipboard.writeText(alvo.textContent).then(
        function () { dizer(b, 'Copiado.'); },
        function () { dizer(b, 'Não foi possível copiar. Selecione o texto e copie à mão.', true); }
      );
    });
    document.addEventListener('htmx:afterSettle', function (e) { preparar(e.target && e.target.querySelectorAll ? e.target : document); });
    document.addEventListener('DOMContentLoaded', function () { preparar(); });
  }
  function abrirAlvo() {
    var id;
    try { id = decodeURIComponent(location.hash.slice(1)); } catch (e) { return; }
    var el = id && document.getElementById(id);
    if (!el) return;
    for (var n = el; n; n = n.parentElement) if (n.tagName === 'DETAILS') n.open = true;
    el.scrollIntoView({ block: 'start' });
  }
  function abas() {
    var nav = document.querySelector('.abas');
    var faixa = nav && nav.querySelector('.abas-in');
    if (!faixa) return;
    function marcar() {
      var rola = faixa.scrollWidth > faixa.clientWidth + 1;
      faixa.toggleAttribute('data-esq', rola && faixa.scrollLeft > 1);
      faixa.toggleAttribute('data-dir', rola && faixa.scrollLeft < faixa.scrollWidth - faixa.clientWidth - 1);
      var itens = faixa.querySelectorAll('li');
      var linhas = 0, ultimoTop = -Infinity;
      itens.forEach(function (li) {
        var top = li.getBoundingClientRect().top;
        if (top - ultimoTop > 4) { linhas++; ultimoTop = top; }
      });
      if (linhas >= 2) nav.setAttribute('data-linhas', String(Math.min(linhas, 4)));
      else nav.removeAttribute('data-linhas');
    }
    var atual = faixa.querySelector('a[aria-current="page"]');
    var fim = faixa.querySelector('.abas-fim');
    var presa = fim && getComputedStyle(fim).position === 'sticky' ? fim.getBoundingClientRect().width : 0;
    // A aba Pendências presa já está inteira à vista: com ela ativa a faixa fica onde está, com Todos à esquerda.
    if (atual && faixa.scrollWidth > faixa.clientWidth + 1 && !(presa && fim.contains(atual))) {
      var f = faixa.getBoundingClientRect(), a = atual.getBoundingClientRect();
      faixa.scrollLeft += a.left - f.left - Math.max(0, (f.width - presa - a.width) / 2);
    }
    faixa.addEventListener('scroll', marcar, { passive: true });
    window.addEventListener('resize', marcar);
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(marcar);
    marcar();
  }
  // Abas da spec: uma linha que rola. Marca as bordas com conteúdo escondido e põe a aba atual na vista.
  function abasDaSpec(raiz) {
    (raiz || document).querySelectorAll('.spec-abas ul:not([data-rola])').forEach(function (ul) {
      ul.setAttribute('data-rola', '');
      function marcar() {
        // O painel sai da página numa troca do htmx: o ouvinte do resize sai junto.
        if (!ul.isConnected) { window.removeEventListener('resize', marcar); return; }
        var rola = ul.scrollWidth > ul.clientWidth + 1;
        ul.toggleAttribute('data-esq', rola && ul.scrollLeft > 1);
        ul.toggleAttribute('data-dir', rola && ul.scrollLeft < ul.scrollWidth - ul.clientWidth - 1);
      }
      var atual = ul.querySelector('a[aria-current="page"]');
      if (atual && ul.scrollWidth > ul.clientWidth + 1) {
        var f = ul.getBoundingClientRect(), a = atual.getBoundingClientRect();
        ul.scrollLeft += a.left - f.left - Math.max(0, (f.width - a.width) / 2);
      }
      ul.addEventListener('scroll', marcar, { passive: true });
      window.addEventListener('resize', marcar);
      if (document.fonts && document.fonts.ready) document.fonts.ready.then(marcar);
      marcar();
    });
  }
  // Formulários de resposta com envio ainda não terminado (em voo ou na fila do htmx). O controle
  // é por formulário, e não por evento: um envio que o htmx abandona (formulário já fora da página
  // quando a vez dele chega) nunca dispara htmx:afterRequest, e por isso quem saiu do <body> não
  // conta. Quando esvazia, roda o que esperou.
  function envios() {
    var abertos = new Set(), esperas = [], fixos = new WeakMap();
    var AVISO = 'Aguardando o envio das respostas…';
    function pendentes() {
      abertos.forEach(function (f) { if (!f.isConnected) abertos.delete(f); });
      return abertos.size;
    }
    function indicar(on) {
      var av = document.getElementById('espera'), pr = document.getElementById('principal');
      if (av) av.textContent = on ? AVISO : '';
      if (pr) { if (on) pr.setAttribute('aria-busy', 'true'); else pr.removeAttribute('aria-busy'); }
    }
    function liberar() {
      if (pendentes()) return;
      var fila = esperas;
      esperas = [];
      indicar(false);
      fila.forEach(function (f) { f(); });
    }
    function espera(chave, f) {
      esperas = esperas.filter(function (e) { return e.chave !== chave; });
      esperas.push(Object.assign(f, { chave: chave }));
      indicar(true);
    }
    function deResposta(el) { return el && el.closest && el.closest('form.resposta[hx-post], form.msg-form[hx-post]'); }
    // O que a pessoa escolheu ao clicar em Enviar é o que vai ao servidor, mesmo que o pedido saia
    // da fila depois: guardamos a opção e o texto no envio e travamos os campos até a resposta.
    function fixar(f) {
      var o = f.querySelector('input[name="opcao"]:checked'), t = f.querySelector('textarea[name="texto"]');
      fixos.set(f, { opcao: o ? o.value : null, texto: t ? t.value : '' });
      if (t) t.readOnly = true;
      f.querySelectorAll('input[name="opcao"]').forEach(function (r) { r.disabled = true; });
      var b = f.querySelector('button[type="submit"]');
      if (b) b.disabled = true;
      f.setAttribute('aria-busy', 'true');
    }
    function soltar(f) {
      fixos.delete(f);
      var t = f.querySelector('textarea[name="texto"]');
      if (t) t.readOnly = false;
      f.querySelectorAll('input[name="opcao"]').forEach(function (r) { r.disabled = false; });
      var b = f.querySelector('button[type="submit"]');
      if (b) b.disabled = false;
      f.removeAttribute('aria-busy');
    }
    function encerrar(f) {
      if (f && abertos.delete(f)) { soltar(f); liberar(); }
    }
    // Em captura, antes do htmx: o segundo envio do mesmo formulário (toque repetido) é ignorado.
    document.addEventListener('submit', function (e) {
      var f = deResposta(e.target);
      if (!f) return;
      if (abertos.has(f)) { e.preventDefault(); e.stopImmediatePropagation(); return; }
      abertos.add(f);
      var erro = f.querySelector('.erro');
      if (erro) erro.replaceChildren();
      fixar(f);
    }, true);
    document.addEventListener('htmx:configRequest', function (e) {
      var f = e.detail.elt, s = fixos.get(f);
      if (!s) return;
      if (s.opcao === null) delete e.detail.parameters.opcao; else e.detail.parameters.opcao = s.opcao;
      e.detail.parameters.texto = s.texto;
    });
    document.addEventListener('htmx:confirm', function (e) {
      var d = e.detail;
      if (pendentes() && d.elt.closest && d.elt.closest('.filtros')) {
        e.preventDefault();
        espera('filtro', function () { d.issueRequest(true); });
      }
    });
    document.addEventListener('htmx:afterRequest', function (e) {
      var f = deResposta(e.detail.elt);
      if (f && f.matches('form.msg-form') && e.detail.successful) {
        var t = f.querySelector('textarea[name="texto"]');
        if (t) t.value = '';
      }
      encerrar(f);
      liberar();
    });
    // O htmx dispara htmx:afterRequest antes destes três: o formulário já está solto e a fila segue.
    var FALHA = 'Não foi possível confirmar o envio. Confira se a resposta já aparece como respondida antes de enviar de novo. O texto continua aqui.';
    var FALHA_MSG = 'Não foi possível confirmar o envio. Confira se a mensagem já aparece na lista antes de enviar de novo. O texto continua aqui.';
    function falhou(e) {
      var f = deResposta(e.detail.elt), erro = f && f.isConnected && f.querySelector('.erro');
      if (!erro) return;
      var p = document.createElement('p');
      p.textContent = f.matches('form.msg-form') ? FALHA_MSG : FALHA;
      erro.replaceChildren(p);
    }
    ['htmx:sendError', 'htmx:timeout', 'htmx:sendAbort'].forEach(function (ev) { document.addEventListener(ev, falhou); });
    document.addEventListener('htmx:validation:halted', function (e) { encerrar(deResposta(e.detail.elt)); });
    // O htmx só envia o pedido do histórico se o evento não for cancelado: guardamos o pedido e o
    // enviamos quando o último envio terminar.
    document.addEventListener('htmx:historyCacheMiss', function (e) {
      if (!pendentes()) return;
      e.preventDefault();
      espera('historico', function () { e.detail.xhr.send(); });
    });
    window.addEventListener('beforeunload', function (e) {
      if (!pendentes()) return;
      e.preventDefault();
      e.returnValue = '';
    });
  }
  // Item de pendência em edição: tem formulário e está aberto, ou tem texto digitado. A opção
  // marcada (rádio) conta só com o item aberto: fechado, refazer a escolha custa um clique e
  // reter por ela não tem saída (o rádio não se desmarca ao fechar), ao contrário do texto, que se
  // perde e por isso é protegido.
  function emEdicao(d) {
    if (!d.querySelector('form.resposta')) return false;
    if (d.open) return true;
    var t = d.querySelector('textarea');
    // Texto alterado e não vazio: o campo do "Trocar a resposta" já vem com a resposta anterior, e
    // apagá-lo por inteiro não deixa nada a proteger.
    return !!t && t.value !== t.defaultValue && t.value.trim() !== '';
  }
  var AVISO = {
    resolvida: 'Esta pendência foi resolvida depois que você a abriu e já não aceita resposta (enviar dará erro). O que você digitou continua aqui para você copiar; o item sai da lista quando você o fecha sem texto digitado.',
    respondida: 'Esta pendência foi respondida por outra pessoa depois que você a abriu. O que você digitou continua aqui; o item é atualizado quando você o fecha sem texto digitado ou envia a resposta (que troca a anterior).'
  };
  // Marca o item retido de forma visível mesmo fechado: um selo no <summary> e o aviso no corpo.
  function marcarRetido(d, estado) {
    d.setAttribute('data-desatualizada', estado);
    var sum = d.querySelector(':scope > summary'), corpo = d.querySelector('.pend-corpo');
    if (sum) {
      var alvo = sum.querySelector('.pend-estado') || sum;
      var m = alvo.querySelector('[data-marca-desatualizada]');
      if (!m) {
        m = document.createElement('span');
        m.className = 'selo selo-aviso';
        m.setAttribute('data-marca-desatualizada', '');
        alvo.insertBefore(m, alvo.firstChild);
      }
      m.textContent = 'mudou: ' + estado;
      m.title = 'Esta pendência mudou depois que você a abriu; o que você digitou foi mantido.';
    }
    if (corpo) {
      var av = corpo.querySelector('[data-aviso-desatualizada]');
      if (!av) {
        av = document.createElement('p');
        av.className = 'aviso';
        av.setAttribute('role', 'status');
        av.setAttribute('data-aviso-desatualizada', '');
        corpo.insertBefore(av, corpo.firstChild);
      }
      av.textContent = AVISO[estado] || AVISO.respondida;
    }
  }
  // "Nenhuma pendência." só aparece com a lista da US sem item (o retido ainda é item).
  function sincronizarVazio() {
    document.querySelectorAll('p[id$="-vazio"]').forEach(function (p) {
      var lista = document.getElementById(p.id.slice(0, -'-vazio'.length) + '-pend');
      if (lista) p.hidden = !!lista.querySelector('details.pend');
    });
  }
  function retencao() {
    document.addEventListener('htmx:oobBeforeSwap', function (e) {
      var d = e.detail && e.detail.target;
      if (!d || !d.matches || !d.matches('details.pend') || !emEdicao(d)) return;
      e.detail.shouldSwap = false;
      var novo = e.detail.fragment && e.detail.fragment.querySelector && e.detail.fragment.querySelector('details.pend');
      marcarRetido(d, (novo && novo.getAttribute('data-estado')) || 'resolvida');
    });
    document.addEventListener('htmx:afterRequest', function (e) {
      if (e.target && e.target.id === 'vivo') sincronizarVazio();
    });
    // Fechar o item retido, sem texto digitado, aplica a mudança na hora.
    document.addEventListener('toggle', function (e) {
      var d = e.target;
      if (!d || !d.matches || !d.matches('details.pend[data-desatualizada]') || d.open || emEdicao(d)) return;
      var v = document.getElementById('vivo');
      if (v && window.htmx) window.htmx.trigger(v, 'vivo-agora');
    }, true);
  }
  envios();
  retencao();
  copiar();
  window.addEventListener('hashchange', abrirAlvo);
  document.addEventListener('htmx:afterSettle', function (e) { abasDaSpec(e.target && e.target.querySelectorAll ? e.target : document); });
  document.addEventListener('DOMContentLoaded', function () {
    abas();
    abasDaSpec();
    abrirAlvo();
  });
})();

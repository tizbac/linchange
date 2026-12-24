/* MarkText web wrapper around Muya (@muyajs/core).
 *
 * This is linchange's own thin host around the MIT-licensed Muya editor. It
 * implements the StoryTold Craft host bridge used by the Files page and the
 * mail attachment viewer:
 *
 *   app -> page   marktext:ready   { version, appVersion }
 *   page -> app   marktext:open    { name, bytes }
 *   app -> page   marktext:save    { name, saveAs, bytes }
 *   app -> page   marktext:dirty   { dirty }
 *   app -> page   marktext:failed  { error }
 *
 * and the control channel `window.marktext.execute('file.save', {})`.
 * Without `?host=parent` inside a frame it works as a normal standalone editor
 * with local Open and Save.
 */
(function () {
  'use strict';

  var MUYA_VERSION = '0.2.0';
  var CONTRACT_VERSION = '1';
  var params = new URLSearchParams(window.location.search);
  var hostMode = params.get('host') === 'parent' && window.parent && window.parent !== window;
  var encoder = new TextEncoder();
  var decoder = new TextDecoder('utf-8');

  var scrollEl = document.getElementById('editor-scroll');
  var editorEl = document.getElementById('muya-editor');
  var statusEl = document.getElementById('status');
  var errorEl = document.getElementById('error');
  var openBtn = document.getElementById('open-btn');
  var saveBtn = document.getElementById('save-btn');
  var fileInput = document.getElementById('file-input');

  var editor = null;
  var currentName = 'Untitled.md';
  var savedMarkdown = '';
  var dirty = false;
  var postedDirty = null;
  var failed = false;

  function bundle() {
    var api = window['@muyajs/core'];
    if (!api || !api.Muya) throw new Error('Muya did not load');
    return api;
  }

  function chooseLocale(api) {
    var lang = (navigator.language || 'en').toLowerCase();
    if (lang.indexOf('ja') === 0 && api.ja) return api.ja;
    if (lang.indexOf('zh') === 0 && api.zh) return api.zh;
    return api.en;
  }

  function basename(name) {
    var value = String(name || '').trim();
    if (!value) return '';
    value = value.replace(/\\/g, '/');
    var slash = value.lastIndexOf('/');
    if (slash >= 0) value = value.slice(slash + 1);
    return value.slice(0, 255);
  }

  function setTitle() {
    var docTitle = currentName && currentName !== 'Untitled.md' ? currentName + ' — MarkText' : 'MarkText';
    document.title = docTitle;
  }

  function showError(err) {
    var text = err && err.message ? err.message : String(err);
    if (errorEl) {
      errorEl.textContent = text;
      errorEl.hidden = false;
    }
    if (!failed) {
      failed = true;
      if (hostMode) postToHost({ type: 'marktext:failed', error: text });
    }
  }

  function setStatus() {
    if (!statusEl) return;
    if (failed) {
      statusEl.textContent = 'Error';
      return;
    }
    statusEl.textContent = (dirty ? 'Unsaved changes' : 'Saved') + ' · ' + currentName;
  }

  function postToHost(message, transfer) {
    if (!hostMode) return;
    try {
      window.parent.postMessage(message, window.location.origin, transfer || []);
    } catch (err) {
      showError(err);
    }
  }

  function setDirty(value, forcePost) {
    dirty = Boolean(value);
    setStatus();
    if (hostMode && (forcePost || postedDirty !== dirty)) {
      postedDirty = dirty;
      postToHost({ type: 'marktext:dirty', dirty: dirty });
    }
  }

  function markdownNow() {
    if (!editor) return '';
    try {
      return editor.getMarkdown();
    } catch (err) {
      showError(err);
      return savedMarkdown;
    }
  }

  function loadDocument(name, text, markDirty) {
    var cleanName = basename(name) || currentName || 'Untitled.md';
    var content = String(text == null ? '' : text);
    currentName = cleanName;
    if (editor) {
      editor.setContent(content, false);
    }
    savedMarkdown = markDirty ? '' : markdownNow();
    setDirty(Boolean(markDirty), true);
    setTitle();
    setStatus();
  }

  function decodeBytes(bytes) {
    if (bytes == null) return Promise.resolve('');
    if (typeof bytes === 'string') return Promise.resolve(bytes);
    if (typeof Blob !== 'undefined' && bytes instanceof Blob) {
      return bytes.arrayBuffer().then(function (buffer) { return decoder.decode(new Uint8Array(buffer)); });
    }
    if (bytes instanceof ArrayBuffer) return Promise.resolve(decoder.decode(new Uint8Array(bytes)));
    if (ArrayBuffer.isView(bytes)) {
      return Promise.resolve(decoder.decode(new Uint8Array(bytes.buffer, bytes.byteOffset, bytes.byteLength)));
    }
    if (Array.isArray(bytes)) return Promise.resolve(decoder.decode(new Uint8Array(bytes)));
    return Promise.resolve(String(bytes));
  }

  function downloadBytes(name, bytes) {
    var blob = new Blob([bytes], { type: 'text/markdown;charset=utf-8' });
    var url = URL.createObjectURL(blob);
    var a = document.createElement('a');
    a.href = url;
    a.download = name || currentName || 'Untitled.md';
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(function () { URL.revokeObjectURL(url); }, 15000);
  }

  function saveDocument(saveAs) {
    try {
      var markdown = markdownNow();
      var bytes = encoder.encode(markdown);
      if (hostMode) {
        var buffer = bytes.buffer;
        postToHost({
          type: 'marktext:save',
          name: currentName || 'Untitled.md',
          saveAs: Boolean(saveAs),
          bytes: buffer,
        }, [buffer]);
      } else {
        downloadBytes(currentName || 'Untitled.md', bytes);
      }
      savedMarkdown = markdown;
      setDirty(false, true);
      setStatus();
      return Promise.resolve({ ok: true, name: currentName || 'Untitled.md', bytes: bytes.byteLength });
    } catch (err) {
      showError(err);
      return Promise.reject(err);
    }
  }

  function openLocalFile(file) {
    if (!file) return;
    file.arrayBuffer().then(function (buffer) {
      var text = decoder.decode(new Uint8Array(buffer));
      if (hostMode) {
        // A local file opened over a drive document replaces its contents and
        // becomes unsaved work; the next save (or autosave) writes it back.
        currentName = basename(file.name) || currentName;
        loadDocument(currentName, text, true);
      } else {
        loadDocument(file.name, text, false);
      }
    }).catch(showError);
  }

  function onHostMessage(event) {
    if (!hostMode) return;
    if (event.source !== window.parent || event.origin !== window.location.origin) return;
    var data = event.data;
    if (!data || data.type !== 'marktext:open') return;
    decodeBytes(data.bytes).then(function (text) {
      loadDocument(data.name || currentName, text, false);
    }).catch(showError);
  }

  function createEditor(api) {
    var plugins = [
      api.CodeBlockLanguageSelector,
      api.EmojiSelector,
      api.FootnoteTool,
      api.ImageEditTool,
      api.ImageResizeBar,
      api.ImageToolBar,
      api.InlineFormatToolbar,
      api.LinkTools,
      api.ParagraphFrontMenu,
      api.ParagraphQuickInsertMenu,
      api.PreviewToolBar,
      api.TableColumnToolbar,
      api.TableDragBar,
      api.TableRowColumMenu,
    ];
    plugins.forEach(function (plugin) {
      if (plugin && typeof api.Muya.use === 'function') api.Muya.use(plugin);
    });

    editor = new api.Muya(editorEl, {
      locale: chooseLocale(api),
      markdown: '',
      frontMatter: true,
      footnote: true,
      math: true,
      autoPairBracket: true,
      autoPairMarkdownSyntax: true,
      autoPairQuote: true,
      spellcheckEnabled: true,
      hideQuickInsertHint: false,
      listIndentation: 1,
    });
    editor.init();
    editor.on('json-change', function (payload) {
      if (!payload || payload.source !== 'user') return;
      var current = markdownNow();
      setDirty(current !== savedMarkdown);
    });
  }

  function init() {
    try {
      var api = bundle();
      createEditor(api);

      window.marktext = {
        version: MUYA_VERSION,
        execute: function (command, commandParams) {
          var args = commandParams || {};
          if (command === 'file.save') return saveDocument(Boolean(args.saveAs));
          if (command === 'file.open') {
            fileInput.click();
            return Promise.resolve({ ok: true });
          }
          if (command === 'doc.inspect') {
            return Promise.resolve({
              name: currentName,
              dirty: dirty,
              markdown: markdownNow(),
            });
          }
          return Promise.reject(new Error('unsupported command: ' + command));
        },
        request: function (method, requestParams) {
          return window.marktext.execute(method, requestParams);
        },
        getMarkdown: function () { return markdownNow(); },
        setMarkdown: function (markdown, name) {
          loadDocument(name || currentName, String(markdown == null ? '' : markdown), false);
        },
      };

      saveBtn.addEventListener('click', function () { void saveDocument(false); });
      openBtn.addEventListener('click', function () { fileInput.click(); });
      fileInput.addEventListener('change', function () {
        var file = fileInput.files && fileInput.files[0];
        fileInput.value = '';
        openLocalFile(file);
      });
      window.addEventListener('keydown', function (event) {
        if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 's') {
          event.preventDefault();
          void saveDocument(false);
        } else if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 'o') {
          event.preventDefault();
          fileInput.click();
        }
      });
      if (hostMode) window.addEventListener('message', onHostMessage);
      if (!hostMode) {
        window.addEventListener('beforeunload', function (event) {
          if (!dirty) return;
          event.preventDefault();
          event.returnValue = '';
        });
      }

      // Apply the parent's colour theme when it is same-origin, as it is in
      // linchange Files. Outside linchange the stylesheet follows the system
      // colour scheme.
      try {
        if (hostMode && window.parent.document && window.parent.document.documentElement) {
          var theme = window.parent.document.documentElement.dataset.theme;
          if (theme === 'dark' || theme === 'light') document.documentElement.dataset.theme = theme;
        }
      } catch (err) {
        // Cross-origin parent: keep the system theme.
      }

      setTitle();
      setStatus();
      saveBtn.disabled = false;
      if (hostMode) {
        postToHost({
          type: 'marktext:ready',
          version: CONTRACT_VERSION,
          appVersion: MUYA_VERSION,
        });
      }
    } catch (err) {
      showError(err);
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();

;;;; SPDX-License-Identifier: MIT
;;;; pi-tui helpers against the host's published state and in-process fixtures.
(in-package #:pig-tests)

(defun tv-same (a b)
  "Strict structural equality (the harness's check= is case-insensitive on strings)."
  (cond ((and (stringp a) (stringp b)) (string= a b))
        ((and (realp a) (realp b)) (= a b))
        ((and (consp a) (consp b)) (and (tv-same (car a) (car b)) (tv-same (cdr a) (cdr b))))
        ((and (vectorp a) (vectorp b) (not (stringp a)) (not (stringp b))) (and (= (length a) (length b)) (every #'tv-same a b)))
        ((and (hash-table-p a) (hash-table-p b)) (pig::ts-json-equal a b))
        (t (eql a b))))

(defmacro check= (expected actual &optional message)
  `(let ((e ,expected) (a ,actual))
     (check (tv-same e a) (format nil "expected ~S, got ~S~@[ (~A)~]" e a ,message))))

(defun tv-keys (value) (cond ((stringp value) (list value)) ((eq value :null) '()) (t (coerce value 'list))))

(defun tv-conflicts (conflicts)
  (mapcar (lambda (c) (list (pig:tui-keybinding-conflict-key c) (pig:tui-keybinding-conflict-keybindings c))) conflicts))

;;; ------------------------------------------------------------------ the host's published state

(defun tv-state (submit confirm images)
  (pig:obj "keybindings"
           (pig:obj "definitions" (pig:obj "tui.input.submit" (pig:obj "defaultKeys" (vector "enter") "description" "Submit input")
                                           "tui.select.confirm" (pig:obj "defaultKeys" (vector confirm) "description" "Confirm selection (host)")
                                           "x.probe.a" (pig:obj "defaultKeys" "ctrl+a" "description" "Probe A")
                                           "x.probe.b" (pig:obj "defaultKeys" (vector "ctrl+b")))
                    "userBindings" (pig:obj "tui.input.submit" (vector submit) "x.probe.a" (vector "ctrl+k") "x.probe.b" "ctrl+k"))
           "terminalCapabilities" (pig:obj "images" images "trueColor" (if (equal images "iterm2") t :false) "hyperlinks" (if (equal images "iterm2") t :false))))

(deftest tui-state-follows-the-host
  (pig::ts-apply-host-state (tv-state "ctrl+y" "ctrl+j" "iterm2"))
  (let ((manager (pig:tui-get-keybindings)))
    (check= #("ctrl+y") (pig:tui-keybindings-get-keys manager "tui.input.submit"))
    (check= #("ctrl+j") (pig:tui-keybindings-get-keys manager "tui.select.confirm"))
    (check (pig:tui-keybindings-matches manager (string (code-char 25)) "tui.input.submit"))
    (check (not (pig:tui-keybindings-matches manager (string (code-char 13)) "tui.input.submit")))
    (check (pig:tui-keybindings-matches manager (string (code-char 11)) "x.probe.b"))
    (check= '(("ctrl+k" ("x.probe.a" "x.probe.b"))) (tv-conflicts (pig:tui-keybindings-get-conflicts manager)))
    (check= "Probe A" (pig:tui-keybinding-definition-description (pig:tui-keybindings-get-definition manager "x.probe.a")))
    (check (null (pig:tui-keybindings-get-definition manager "x.probe.missing")))
    (check= "ctrl+y" (pig:key-text "tui.input.submit") "the host's table, not Pi's default")
    (check= "" (pig:key-text "x.probe.missing")))
  (let ((caps (pig:tui-get-capabilities)))
    (check= (list "iterm2" t t) (list (pig:tui-capabilities-images caps) (pig:tui-capabilities-true-color caps) (pig:tui-capabilities-hyperlinks caps)))
    (check= "truecolor" (pig:tui-get-terminal-color-mode)))
  ;; A later publication replaces both.
  (pig::ts-apply-host-state (tv-state "ctrl+u" "ctrl+n" "kitty"))
  (check= #("ctrl+u") (pig:tui-keybindings-get-keys (pig:tui-get-keybindings) "tui.input.submit"))
  (check= (list "kitty" nil nil) (let ((caps (pig:tui-get-capabilities))) (list (pig:tui-capabilities-images caps) (pig:tui-capabilities-true-color caps) (pig:tui-capabilities-hyperlinks caps))))
  (check= "256color" (pig:tui-get-terminal-color-mode))
  ;; An explicit install supersedes what the host published before it; the host's next publication replaces it.
  (let ((own (pig:tui-make-keybindings-manager (pig:obj "x.probe" (pig:make-tui-keybinding-definition (vector "ctrl+q"))))))
    (pig:tui-set-keybindings own)
    (check= #("ctrl+q") (pig:tui-keybindings-get-keys (pig:tui-get-keybindings) "x.probe"))
    (pig:tui-keybindings-set-user-bindings (pig:tui-get-keybindings) (pig:obj "x.probe" (vector "ctrl+w")))
    (check= #("ctrl+w") (pig:tui-keybindings-get-keys (pig:tui-get-keybindings) "x.probe")))
  (pig::ts-apply-host-state (tv-state "ctrl+t" "ctrl+n" "kitty"))
  (check= #("ctrl+t") (pig:tui-keybindings-get-keys (pig:tui-get-keybindings) "tui.input.submit"))
  ;; setCapabilities and the overrides.
  (pig:tui-set-capabilities (pig:make-tui-capabilities "kitty" nil nil))
  (check= "256color" (pig:tui-get-terminal-color-mode))
  (pig:tui-set-capabilities (pig:make-tui-capabilities nil t nil))
  (check= "truecolor" (pig:tui-get-terminal-color-mode))
  (pig:tui-set-capability-overrides :hyperlinks t)
  (check (pig:tui-capabilities-hyperlinks (pig:tui-get-capabilities)))
  (pig:tui-set-capability-overrides)
  (pig:tui-reset-capabilities-cache)
  (check= "kitty" (progn (pig:tui-set-kitty-protocol-active t) (prog1 (and (pig:tui-kitty-protocol-active-p) "kitty") (pig:tui-set-kitty-protocol-active nil))))
  (check (not (pig:tui-kitty-protocol-active-p)))
  (check= "ctrl+x" (pig:tui-key "x" :ctrl))
  (check= "alt+enter" (pig:tui-key :enter :alt))
  (check= "ctrl+shift+p" (pig:tui-key "p" :ctrl :shift)))

(deftest key-text-formats-like-pi
  (check= "Ctrl+Y" (pig:format-key-text "ctrl+y" t))
  (check= "ctrl+y/enter" (pig:format-key-text "ctrl+y/enter"))
  (check= (if (member :darwin *features*) "option+left" "alt+left") (pig:format-key-text "alt+left")))

(deftest get-select-page-index-moves-by-a-page-and-clamps
  (let ((manager (pig:tui-make-keybindings-manager pig:*tui-keybindings*))
        (page-up (format nil "~C[5~~" (code-char 27))) (page-down (format nil "~C[6~~" (code-char 27))))
    (check= 5 (pig:tui-get-select-page-index manager page-down 2 20 3))
    (check= 0 (pig:tui-get-select-page-index manager page-up 2 20 3) "clamped at the first item")
    (check= 19 (pig:tui-get-select-page-index manager page-down 18 20 5) "clamped at the last item")
    (check= 0 (pig:tui-get-select-page-index manager page-down 0 0 5) "an empty list answers 0 for a page key")
    (check= 0 (pig:tui-get-select-page-index manager page-up 0 0 5))
    (check (null (pig:tui-get-select-page-index manager "x" 2 20 3)) "not a page key")))

(deftest render-hints-read-the-host-keybindings
  (pig::ts-apply-host-state (tv-state "ctrl+y" "ctrl+j" "iterm2"))
  (let ((context (pig:make-tool-render-context)) (options (pig:obj "expanded" t)))
    (check= "ctrl+y" (pig:tool-render-context-key-text context "tui.input.submit") "the host's table, not Pi's default")
    (check= "ctrl+y" (pig:message-render-options-key-text options "tui.input.submit"))
    (check= "ctrl+y" (pig:entry-render-options-key-text options "tui.input.submit"))
    (check= "" (pig:entry-render-options-key-text options "x.probe.missing"))
    (check= (pig:key-hint "tui.input.submit" "to go") (pig:tool-render-context-key-hint context "tui.input.submit" "to go"))
    (check= (pig:key-hint "tui.input.submit" "to go") (pig:message-render-options-key-hint options "tui.input.submit" "to go"))
    (check= (pig:key-hint "tui.input.submit" "to go") (pig:entry-render-options-key-hint options "tui.input.submit" "to go"))))
package skills

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
)

// Command es un ejecutable que una skill expone para invocarlo por nombre
// desnudo desde la herramienta shell (`browser-ctl open …`), sin rutas ni
// `cd` a la carpeta de la skill. Es el PLUS de Lilith sobre el estándar de
// Agent Skills: la skill deja su compilado en `bin/` (o un script en
// `scripts/`) y Lilith lo registra en una tabla de comandos.
//
// Exactamente una de estas formas de ejecución aplica:
//   - Target != "" y Via == "": ejecutar el binario directamente.
//   - Target != "" y Via != "": ejecutar el script Target con el intérprete
//     que nombra Via ("python", "sh" o "powershell").
//   - Run != nil: ejecutar el argv ya resuelto declarado en el frontmatter.
type Command struct {
	Name        string // nombre público (kebab-case, minúsculas)
	SkillName   string // skill propietaria
	SkillDir    string // ruta absoluta a la carpeta de la skill
	Description string // descripción opcional del frontmatter
	Target      string // ruta absoluta al binario o script
	Via         string // "", "python", "sh" o "powershell"
	Run         []string
	// CwdSkill ejecuta el comando con cwd en la carpeta de la skill en vez
	// del cwd de la sesión (frontmatter: `cwd: skill`).
	CwdSkill bool
	// Vault marca el comando como consumidor de la bóveda web (frontmatter
	// `vault: true`): invocado como `<nombre> fill-login <dominio>`, la
	// herramienta shell adjunta la credencial de ese dominio por la stdin
	// del proceso (ver shell.Request.SkillStdin). El comando declara así
	// que sabe recibir el payload; sin la marca no se adjunta nada.
	Vault bool
}

// Conflict registra un nombre de comando de skill que NO se indexó porque el
// sistema ya lo reclama. La política es que el sistema siempre gana: un
// comando de skill nunca sombrea un builtin, la caja Go ni un ejecutable
// real del PATH, y entre skills gana la primera descubierta.
type Conflict struct {
	Name      string
	SkillName string // skill que perdió el nombre
	Winner    string // "portable shell builtin" | "portable toolbox" | "PATH" | "skill <nombre>"
	Detail    string // p. ej. la ruta resuelta en PATH
}

// MissingBinary registra un comando que una skill trae sólo para otras
// plataformas: en la plataforma actual no se indexa, pero queda constancia
// para poder dar un error explícito si el modelo lo invoca por nombre.
type MissingBinary struct {
	Name      string
	SkillName string
	Detail    string
}

// Registry es la tabla de comandos de skill construida al descubrir las
// skills. Es inmutable una vez construida; se reconstruye cuando cambia el
// catálogo o las preferencias.
type Registry struct {
	Commands map[string]Command
	Names    []string // nombres indexados, ordenados
	BySkill  map[string][]string
	// DisabledBySkill lista los comandos que cada skill deshabilitada
	// aportaría si estuviera habilitada (no se indexan).
	DisabledBySkill map[string][]string
	Conflicts       []Conflict
	Missing         []MissingBinary

	unavailable map[string]string // nombre -> motivo explícito (sólo otra plataforma)
}

// Lookup devuelve el comando indexado con ese nombre.
func (r *Registry) Lookup(name string) (Command, bool) {
	if r == nil {
		return Command{}, false
	}
	cmd, ok := r.Commands[strings.ToLower(strings.TrimSpace(name))]
	return cmd, ok
}

// UnavailableReason explica por qué un nombre conocido no está disponible en
// esta plataforma (la skill no trae binario para ella). "" si no consta.
func (r *Registry) UnavailableReason(name string) string {
	if r == nil {
		return ""
	}
	return r.unavailable[strings.ToLower(strings.TrimSpace(name))]
}

// ForSkill devuelve los comandos indexados que aporta una skill.
func (r *Registry) ForSkill(skillName string) []Command {
	if r == nil {
		return nil
	}
	names := r.BySkill[skillName]
	out := make([]Command, 0, len(names))
	for _, name := range names {
		if cmd, ok := r.Commands[name]; ok {
			out = append(out, cmd)
		}
	}
	return out
}

// DisabledCommandSkill devuelve la skill deshabilitada que aportaría el
// comando indicado, si consta: permite dar un error explícito al invocarlo
// en vez de un "command not found" genérico.
func (r *Registry) DisabledCommandSkill(name string) (string, bool) {
	if r == nil {
		return "", false
	}
	name = strings.ToLower(strings.TrimSpace(name))
	for skill, names := range r.DisabledBySkill {
		for _, n := range names {
			if n == name {
				return skill, true
			}
		}
	}
	return "", false
}

// ConflictsForSkill devuelve los conflictos registrados de una skill.
func (r *Registry) ConflictsForSkill(skillName string) []Conflict {
	if r == nil {
		return nil
	}
	var out []Conflict
	for _, c := range r.Conflicts {
		if c.SkillName == skillName {
			out = append(out, c)
		}
	}
	return out
}

// Empty informa si el registro no indexó ningún comando.
func (r *Registry) Empty() bool { return r == nil || len(r.Commands) == 0 }

// CommandBuildOptions controla la construcción del registro.
type CommandBuildOptions struct {
	GOOS   string // vacío = runtime.GOOS
	GOARCH string // vacío = runtime.GOARCH
	// Disabled marca las skills deshabilitadas (p. ej. DisabledSkills de
	// /config): sus comandos no se indexan y quedan en DisabledBySkill.
	Disabled func(skillName string) bool
	// Reserved mapea nombres que siempre ganan a la etiqueta del ganador
	// ("portable shell builtin", "portable toolbox", …): la shell pasa sus
	// builtins y su caja Go. Un comando de skill con ese nombre no se indexa
	// y el choque queda en Conflicts.
	Reserved map[string]string
	// LookPath resuelve un ejecutable nativo en PATH; nil usa exec.LookPath.
	LookPath func(name string) (string, bool)
}

// BuildCommandRegistry descubre los comandos de todas las skills de la
// lista, en orden: entre skills con el mismo nombre de comando gana la
// primera de la lista y el choque queda registrado.
func BuildCommandRegistry(list []Skill, opts CommandBuildOptions) *Registry {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.GOARCH
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = func(name string) (string, bool) {
			path, err := exec.LookPath(name)
			if err != nil && path == "" {
				return "", false
			}
			return path, true
		}
	}
	reg := &Registry{
		Commands:        map[string]Command{},
		BySkill:         map[string][]string{},
		DisabledBySkill: map[string][]string{},
		unavailable:     map[string]string{},
	}
	for _, s := range list {
		cmds, missing := DiscoverCommands(s, goos, goarch)
		if opts.Disabled != nil && opts.Disabled(s.Name) {
			names := make([]string, 0, len(cmds))
			for _, c := range cmds {
				names = append(names, c.Name)
			}
			if len(names) > 0 {
				reg.DisabledBySkill[s.Name] = names
			}
			continue
		}
		for _, m := range missing {
			reg.Missing = append(reg.Missing, m)
			if _, taken := reg.Commands[m.Name]; !taken {
				if _, seen := reg.unavailable[m.Name]; !seen {
					reg.unavailable[m.Name] = m.Detail
				}
			}
		}
		for _, cmd := range cmds {
			if winner, reserved := opts.Reserved[cmd.Name]; reserved {
				reg.Conflicts = append(reg.Conflicts, Conflict{
					Name: cmd.Name, SkillName: s.Name, Winner: winner,
					Detail: "el nombre ya lo resuelve el sistema; el comando de la skill no se registra",
				})
				continue
			}
			if existing, taken := reg.Commands[cmd.Name]; taken {
				reg.Conflicts = append(reg.Conflicts, Conflict{
					Name: cmd.Name, SkillName: s.Name, Winner: "skill " + existing.SkillName,
					Detail: "otra skill ya registró este comando; gana la primera descubierta",
				})
				continue
			}
			if path, found := lookPath(cmd.Name); found {
				reg.Conflicts = append(reg.Conflicts, Conflict{
					Name: cmd.Name, SkillName: s.Name, Winner: "PATH", Detail: path,
				})
				continue
			}
			reg.Commands[cmd.Name] = cmd
			reg.BySkill[s.Name] = append(reg.BySkill[s.Name], cmd.Name)
		}
	}
	reg.Names = make([]string, 0, len(reg.Commands))
	for name := range reg.Commands {
		reg.Names = append(reg.Names, name)
	}
	sort.Strings(reg.Names)
	for skill := range reg.BySkill {
		sort.Strings(reg.BySkill[skill])
	}
	return reg
}

var commandNameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func validCommandName(name string) bool { return commandNameRe.MatchString(name) }

// declTruthy interpreta los booleanos del frontmatter (`vault: true`).
func declTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}

type commandCandidate struct {
	cmd  Command
	rank int // 1 = bin/ o scripts/, 2 = bin/<os>-<arch>/, 3 = frontmatter
}

// DiscoverCommands indexa los comandos de UNA skill para la plataforma
// indicada: convención de `bin/` y `scripts/` más las declaraciones del
// frontmatter `commands:` de su SKILL.md (que mandan sobre la convención).
// Los comandos que la skill trae sólo para otras plataformas se devuelven
// como MissingBinary.
func DiscoverCommands(s Skill, goos, goarch string) (cmds []Command, missing []MissingBinary) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	base := s.BaseDir
	if strings.TrimSpace(base) == "" {
		return nil, nil
	}
	candidates := map[string]commandCandidate{}
	missingSeen := map[string]bool{}
	addMissing := func(name, detail string) {
		if name == "" || missingSeen[name] {
			return
		}
		missingSeen[name] = true
		missing = append(missing, MissingBinary{Name: name, SkillName: s.Name, Detail: detail})
	}
	put := func(c Command, rank int) {
		if !validCommandName(c.Name) {
			return
		}
		// A igual rango gana el primer candidato descubierto (bin/ antes que
		// scripts/, orden alfabético dentro de cada carpeta): el resultado es
		// determinista y el frontmatter (rango 3) siempre puede reemplazar.
		if existing, ok := candidates[c.Name]; ok && existing.rank >= rank {
			return
		}
		candidates[c.Name] = commandCandidate{cmd: c, rank: rank}
	}

	// --- Convención: bin/ (con variantes bin/<os>-<arch>/) ---
	// Se busca en la carpeta del SKILL.md y, si esa carpeta se llama
	// literalmente "skill" (layout de repositorio: <raíz>/skill/SKILL.md
	// con el compilado en <raíz>/bin/, como ThowiLabs/browser-ctl),
	// también en la carpeta padre. A igual nombre y rango manda la
	// carpeta del SKILL.md, que se escanea primero.
	bases := commandBaseDirs(s)
	for _, cmdBase := range bases {
		scanBinConvention(filepath.Join(cmdBase, "bin"), cmdBase, s, goos, goarch, put, addMissing)
	}

	// --- Convención: scripts/ por extensión ---
	scriptsDir := filepath.Join(base, "scripts")
	for _, f := range dirFiles(scriptsDir) {
		ext := strings.ToLower(filepath.Ext(f))
		name := strings.ToLower(strings.TrimSuffix(f, filepath.Ext(f)))
		target := filepath.Join(scriptsDir, f)
		switch ext {
		case ".py":
			ensureExecutable(target, goos)
			put(Command{Name: name, SkillName: s.Name, SkillDir: base, Target: target, Via: "python"}, 1)
		case ".sh":
			ensureExecutable(target, goos)
			put(Command{Name: name, SkillName: s.Name, SkillDir: base, Target: target, Via: "sh"}, 1)
		case ".ps1":
			if goos == "windows" {
				put(Command{Name: name, SkillName: s.Name, SkillDir: base, Target: target, Via: "powershell"}, 1)
			} else {
				addMissing(name, "la skill "+s.Name+" sólo trae este comando como script de PowerShell (Windows)")
			}
		}
	}

	annotate := func(name, description, cwd string, vault bool) {
		entry, ok := candidates[name]
		if !ok {
			return // sin archivo por convención no hay comando que anotar
		}
		if strings.TrimSpace(description) != "" {
			entry.cmd.Description = strings.TrimSpace(description)
		}
		if strings.EqualFold(strings.TrimSpace(cwd), "skill") {
			entry.cmd.CwdSkill = true
		}
		if vault {
			entry.cmd.Vault = true
		}
		candidates[name] = entry
	}

	// --- Frontmatter: commands: (manda sobre la convención) ---
	if data, err := os.ReadFile(s.FilePath); err == nil {
		for _, decl := range parseCommandDecls(string(data)) {
			applyCommandDecl(decl, s, bases, goos, goarch, put, addMissing, annotate)
		}
	}

	names := make([]string, 0, len(candidates))
	for name := range candidates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cmds = append(cmds, candidates[name].cmd)
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].Name < missing[j].Name })
	return cmds, missing
}

var platformDirRe = regexp.MustCompile(`^[a-z0-9]+-[a-z0-9]+$`)

func dirFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func scanBinDir(dir string, s Skill, skillDir, goos string, rank int, put func(Command, int)) {
	for _, f := range dirFiles(dir) {
		name, other := binFileCommandName(f, goos)
		if other || name == "" {
			continue
		}
		target := filepath.Join(dir, f)
		ensureExecutable(target, goos)
		put(Command{Name: name, SkillName: s.Name, SkillDir: skillDir, Target: target}, rank)
	}
}

// commandBaseDirs devuelve las carpetas donde se busca el bin/ de una
// skill: la que contiene su SKILL.md y, cuando esa carpeta se llama
// literalmente "skill", también su carpeta padre (layout de repositorio:
// <raíz>/skill/SKILL.md + <raíz>/bin/<binario>).
func commandBaseDirs(s Skill) []string {
	base := strings.TrimSpace(s.BaseDir)
	if base == "" {
		return nil
	}
	dirs := []string{base}
	if strings.EqualFold(filepath.Base(base), "skill") {
		if parent := filepath.Dir(base); parent != "" && parent != base {
			dirs = append(dirs, parent)
		}
	}
	return dirs
}

// scanBinConvention indexa los ejecutables de un directorio bin/ (con sus
// variantes bin/<os>-<arch>/). skillDir es la carpeta a la que se atribuye
// el comando: la que aporta el bin/ (la del SKILL.md o su padre).
func scanBinConvention(binDir, skillDir string, s Skill, goos, goarch string, put func(Command, int), addMissing func(string, string)) {
	entries, err := os.ReadDir(binDir)
	if err != nil {
		return
	}
	currentVariant := goos + "-" + goarch
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dirName := e.Name()
		if dirName == currentVariant {
			scanBinDir(filepath.Join(binDir, dirName), s, skillDir, goos, 2, put)
		} else if platformDirRe.MatchString(dirName) {
			for _, f := range dirFiles(filepath.Join(binDir, dirName)) {
				if name, other := binFileCommandName(f, goos); other {
					addMissing(name, "la skill "+s.Name+" sólo trae el comando para "+dirName)
				}
			}
		}
	}
	for _, f := range dirFiles(binDir) {
		name, other := binFileCommandName(f, goos)
		if other {
			addMissing(name, "la skill "+s.Name+" no trae binario de este comando para "+goos+"/"+goarch)
			continue
		}
		if name == "" {
			continue
		}
		target := filepath.Join(binDir, f)
		ensureExecutable(target, goos)
		put(Command{Name: name, SkillName: s.Name, SkillDir: skillDir, Target: target}, 1)
	}
}

// binFileCommandName normaliza el nombre de un archivo de bin/ a nombre de
// comando para la plataforma. other=true cuando el archivo es un binario de
// otra plataforma (p. ej. .exe en Unix o un binario sin extensión en
// Windows); name="" cuando el archivo no es un binario candidato (docs,
// librerías, …) y debe ignorarse en silencio.
func binFileCommandName(file, goos string) (name string, other bool) {
	lower := strings.ToLower(file)
	if goos == "windows" {
		if strings.HasSuffix(lower, ".exe") {
			return strings.TrimSuffix(lower, ".exe"), false
		}
		if filepath.Ext(lower) == "" {
			return lower, true // binario Unix sin extensión
		}
		return "", false
	}
	if strings.HasSuffix(lower, ".exe") {
		return strings.TrimSuffix(lower, ".exe"), true
	}
	if filepath.Ext(lower) != "" {
		return "", false // p. ej. .so/.dylib/.md dentro de bin/: no es un comando
	}
	return lower, false
}

// ensureExecutable garantiza el bit de ejecución en Unix (en Windows no
// aplica). Es best-effort: un fallo aquí reaparecerá como error explícito al
// invocar el comando.
func ensureExecutable(path, goos string) {
	if goos == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return
	}
	if info.Mode().Perm()&0o111 == 0 {
		_ = os.Chmod(path, info.Mode().Perm()|0o111)
	}
}

// commandDecl es una entrada de la lista `commands:` del frontmatter.
type commandDecl struct {
	Name        string
	Bin         string
	Run         string
	Description string
	OS          string
	Arch        string
	Cwd         string
	Vault       string
}

func applyCommandDecl(decl commandDecl, s Skill, bases []string, goos, goarch string, put func(Command, int), addMissing func(string, string), annotate func(name, description, cwd string, vault bool)) {
	name := strings.ToLower(strings.TrimSpace(decl.Name))
	if !validCommandName(name) {
		return
	}
	if decl.OS != "" && !strings.EqualFold(decl.OS, goos) || decl.Arch != "" && !strings.EqualFold(decl.Arch, goarch) {
		addMissing(name, "la skill "+s.Name+" declara este comando sólo para otra plataforma")
		return
	}
	base := Command{
		Name: name, SkillName: s.Name, SkillDir: s.BaseDir,
		Description: strings.TrimSpace(decl.Description),
		CwdSkill:    strings.EqualFold(strings.TrimSpace(decl.Cwd), "skill"),
		Vault:       declTruthy(decl.Vault),
	}
	switch {
	case strings.TrimSpace(decl.Run) != "":
		argv := splitRunLine(decl.Run)
		if len(argv) == 0 {
			return
		}
		for i, tok := range argv {
			if strings.ContainsAny(tok, `/\`) && !filepath.IsAbs(tok) {
				resolved := ""
				for _, b := range bases {
					cand := filepath.Join(b, tok)
					if !pathInside(b, cand) {
						continue // la declaración no puede salir de la carpeta de la skill
					}
					if _, err := os.Stat(cand); err == nil {
						resolved = cand
						break
					}
					if resolved == "" {
						resolved = cand
					}
				}
				if resolved == "" {
					return
				}
				argv[i] = resolved
			}
		}
		base.Run = argv
		put(base, 3)
	case strings.TrimSpace(decl.Bin) != "":
		abs := ""
		for _, b := range bases {
			cand := filepath.Join(b, decl.Bin)
			if !pathInside(b, cand) {
				continue
			}
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				abs = cand
				base.SkillDir = b
				break
			}
		}
		if abs == "" {
			return
		}
		base.Target = abs
		switch strings.ToLower(filepath.Ext(abs)) {
		case ".py":
			base.Via = "python"
		case ".sh":
			base.Via = "sh"
		case ".ps1":
			if goos != "windows" {
				addMissing(name, "la skill "+s.Name+" sólo trae este comando como script de PowerShell (Windows)")
				return
			}
			base.Via = "powershell"
		}
		ensureExecutable(abs, goos)
		put(base, 3)
	default:
		// Declaración de sólo nombre/descripción: anota el candidato de la
		// convención si existe; sin archivo no hay comando.
		annotate(name, decl.Description, decl.Cwd, declTruthy(decl.Vault))
	}
}

// parseCommandDecls extrae la lista `commands:` del frontmatter de un
// SKILL.md. Es un parser acotado a la forma que el estándar usa:
//
//	commands:
//	  - name: browser-ctl
//	    bin: bin/browser-ctl.exe
//	    description: "…"
//	  - name: otro
//	    run: "python3 scripts/otro.py"
//
// No pretende ser un parser YAML general (igual que el resto del paquete).
func parseCommandDecls(content string) []commandDecl {
	text := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != fmDelim {
		return nil
	}
	var decls []commandDecl
	inCommands := false
	var current *commandDecl
	flush := func() {
		if current != nil {
			decls = append(decls, *current)
			current = nil
		}
	}
	for i := 1; i < len(lines); i++ {
		raw := lines[i]
		trim := strings.TrimSpace(raw)
		if trim == fmDelim {
			break
		}
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " \t"))
		if indent == 0 {
			flush()
			key, _, ok := skillSplitKV(trim)
			inCommands = ok && strings.EqualFold(key, "commands")
			continue
		}
		if !inCommands {
			continue
		}
		if strings.HasPrefix(trim, "- ") || trim == "-" {
			flush()
			current = &commandDecl{}
			rest := strings.TrimSpace(strings.TrimPrefix(trim, "-"))
			if rest != "" {
				setDeclField(current, rest)
			}
			continue
		}
		if current != nil {
			setDeclField(current, trim)
		}
	}
	flush()
	return decls
}

func setDeclField(d *commandDecl, line string) {
	key, val, ok := skillSplitKV(line)
	if !ok {
		return
	}
	val = strings.Trim(strings.TrimSpace(val), `"'`)
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "name":
		d.Name = val
	case "bin":
		d.Bin = val
	case "run":
		d.Run = val
	case "description":
		d.Description = val
	case "os":
		d.OS = val
	case "arch":
		d.Arch = val
	case "cwd":
		d.Cwd = val
	case "vault":
		d.Vault = val
	}
}

// splitRunLine divide una línea `run:` en palabras con comillas simples y
// dobles y escapes con backslash fuera de comillas simples. Las rutas deben
// escribirse con "/" (el estándar es multiplataforma).
func splitRunLine(line string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch quote {
		case '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case '"':
			switch c {
			case '"':
				quote = 0
			case '\\':
				if i+1 < len(line) {
					i++
					cur.WriteByte(line[i])
				}
			default:
				cur.WriteByte(c)
			}
		default:
			switch c {
			case '\'', '"':
				quote = c
			case '\\':
				if i+1 < len(line) {
					i++
					cur.WriteByte(line[i])
				}
			case ' ', '\t':
				flush()
			default:
				cur.WriteByte(c)
			}
		}
	}
	flush()
	return out
}

func pathInside(base, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(path))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

package shell

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Archive handlers for the portable toolbox: tar, gzip/gunzip and zip/unzip
// built only on the standard library. Extraction is traversal-safe: entry
// names are cleaned and rejected when they would escape the destination.

const portableArchiveLimit = 256 << 20 // total bytes written by one extraction

func portableSafeJoin(dir, name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("empty archive entry name")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive entry %q escapes the destination directory", name)
	}
	return filepath.Join(dir, clean), nil
}

// ---------- tar ----------

func portableTar(ctx context.Context, hc portableHandlerContext, args []string) error {
	var mode byte // 'c', 't' or 'x'
	archiveFile := ""
	gzipFlag := false
	verbose := false
	destDir := hc.Dir
	var operands []string
	parseFlags := func(cluster string) error {
		for _, r := range cluster {
			switch r {
			case 'c', 't', 'x':
				if mode != 0 && mode != byte(r) {
					return fmt.Errorf("conflicting tar modes")
				}
				mode = byte(r)
			case 'z':
				gzipFlag = true
			case 'v':
				verbose = true
			case 'f':
				// Value comes from the next argument; handled by caller.
			default:
				return fmt.Errorf("unsupported tar flag %q (subset: -c/-t/-x, -f, -z, -v, -C)", string(r))
			}
		}
		return nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-f" || a == "--file":
			i++
			if i >= len(args) {
				return portableUsage(hc, "tar", "-f requires an archive file")
			}
			archiveFile = args[i]
		case strings.HasPrefix(a, "-f") && len(a) > 2 && !strings.Contains(a, " "):
			archiveFile = a[2:]
		case a == "-C" || a == "--directory":
			i++
			if i >= len(args) {
				return portableUsage(hc, "tar", "-C requires a directory")
			}
			destDir = resolvePortablePath(hc.Dir, args[i])
		case strings.HasPrefix(a, "-C") && len(a) > 2:
			destDir = resolvePortablePath(hc.Dir, a[2:])
		case strings.HasPrefix(a, "-") && a != "-":
			cluster := strings.TrimPrefix(a, "-")
			cluster = strings.TrimPrefix(cluster, "-")
			// Long options are only supported for --file/--directory above.
			if strings.HasPrefix(a, "--") {
				return portableUsage(hc, "tar", "unsupported option: "+a)
			}
			if strings.Contains(cluster, "f") {
				if err := parseFlags(strings.Replace(cluster, "f", "", 1)); err != nil {
					return portableUsage(hc, "tar", err.Error())
				}
				idx := strings.Index(cluster, "f")
				if idx == len(cluster)-1 {
					i++
					if i >= len(args) {
						return portableUsage(hc, "tar", "-f requires an archive file")
					}
					archiveFile = args[i]
				} else {
					archiveFile = cluster[idx+1:]
				}
				continue
			}
			if err := parseFlags(cluster); err != nil {
				return portableUsage(hc, "tar", err.Error())
			}
		case mode == 0 && len(operands) == 0 && !strings.HasPrefix(a, "-") && archiveFile == "":
			// Old-style first-argument flag cluster, e.g. `tar czf out.tgz dir`.
			isCluster := len(a) > 0
			for _, r := range a {
				if !strings.ContainsRune("ctxzvfC", r) {
					isCluster = false
				}
			}
			if isCluster && strings.ContainsAny(a, "ctx") {
				cluster := a
				if strings.Contains(cluster, "f") {
					if err := parseFlags(strings.Replace(cluster, "f", "", 1)); err != nil {
						return portableUsage(hc, "tar", err.Error())
					}
					idx := strings.Index(cluster, "f")
					if idx == len(cluster)-1 {
						i++
						if i >= len(args) {
							return portableUsage(hc, "tar", "-f requires an archive file")
						}
						archiveFile = args[i]
					} else {
						archiveFile = cluster[idx+1:]
					}
				} else if strings.Contains(cluster, "C") {
					if err := parseFlags(strings.Replace(cluster, "C", "", 1)); err != nil {
						return portableUsage(hc, "tar", err.Error())
					}
					idx := strings.Index(cluster, "C")
					if idx == len(cluster)-1 {
						i++
						if i >= len(args) {
							return portableUsage(hc, "tar", "-C requires a directory")
						}
						destDir = resolvePortablePath(hc.Dir, args[i])
					} else {
						destDir = resolvePortablePath(hc.Dir, cluster[idx+1:])
					}
				} else if err := parseFlags(cluster); err != nil {
					return portableUsage(hc, "tar", err.Error())
				}
				continue
			}
			operands = append(operands, a)
		default:
			operands = append(operands, a)
		}
	}
	if mode == 0 {
		return portableUsage(hc, "tar", "one of -c, -t or -x is required")
	}
	if archiveFile == "" {
		return portableUsage(hc, "tar", "an archive file via -f is required (stdin/stdout archives are not supported in the portable subset)")
	}
	if !gzipFlag && (strings.HasSuffix(archiveFile, ".tgz") || strings.HasSuffix(archiveFile, ".tar.gz")) {
		gzipFlag = true
	}
	switch mode {
	case 'c':
		return tarCreate(ctx, hc, archiveFile, gzipFlag, verbose, operands)
	case 't':
		return tarList(ctx, hc, archiveFile, gzipFlag, verbose)
	default:
		return tarExtract(ctx, hc, archiveFile, gzipFlag, verbose, destDir, operands)
	}
}

func tarCreate(ctx context.Context, hc portableHandlerContext, archiveFile string, useGzip, verbose bool, operands []string) error {
	if len(operands) == 0 {
		return portableUsage(hc, "tar", "create requires at least one file or directory")
	}
	out, err := os.Create(resolvePortablePath(hc.Dir, archiveFile))
	if err != nil {
		return portableIOError(hc, "tar", err)
	}
	defer out.Close()
	var sink io.Writer = out
	var gz *gzip.Writer
	if useGzip {
		gz = gzip.NewWriter(out)
		sink = gz
	}
	tw := tar.NewWriter(sink)
	addPath := func(full, arcName string, info os.FileInfo) error {
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(arcName)
		if info.IsDir() && !strings.HasSuffix(header.Name, "/") {
			header.Name += "/"
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if verbose {
			fmt.Fprintln(hc.Stderr, header.Name)
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(full)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = copyWithContext(ctx, tw, f)
		return err
	}
	for _, operand := range operands {
		full := resolvePortablePath(hc.Dir, operand)
		info, err := os.Stat(full)
		if err != nil {
			return portableIOError(hc, "tar", fmt.Errorf("%s: %w", operand, err))
		}
		base := filepath.Clean(operand)
		if !info.IsDir() {
			if err := addPath(full, base, info); err != nil {
				return portableIOError(hc, "tar", err)
			}
			continue
		}
		walkErr := filepath.Walk(full, func(path string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rel, err := filepath.Rel(full, path)
			if err != nil {
				return err
			}
			arcName := base
			if rel != "." {
				arcName = filepath.Join(base, rel)
			}
			return addPath(path, arcName, fi)
		})
		if walkErr != nil {
			return portableIOError(hc, "tar", walkErr)
		}
	}
	if err := tw.Close(); err != nil {
		return portableIOError(hc, "tar", err)
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			return portableIOError(hc, "tar", err)
		}
	}
	return nil
}

func tarOpen(hc portableHandlerContext, archiveFile string, useGzip bool) (*tar.Reader, io.Closer, error) {
	f, err := os.Open(resolvePortablePath(hc.Dir, archiveFile))
	if err != nil {
		return nil, nil, portableIOError(hc, "tar", err)
	}
	var r io.Reader = f
	if useGzip {
		gz, err := gzip.NewReader(f)
		if err != nil {
			f.Close()
			return nil, nil, portableIOError(hc, "tar", err)
		}
		return tar.NewReader(gz), f, nil
	}
	return tar.NewReader(r), f, nil
}

func tarList(ctx context.Context, hc portableHandlerContext, archiveFile string, useGzip, verbose bool) error {
	tr, closer, err := tarOpen(hc, archiveFile, useGzip)
	if err != nil {
		return err
	}
	defer closer.Close()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		header, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return portableIOError(hc, "tar", err)
		}
		if verbose {
			fmt.Fprintf(hc.Stdout, "%s %8d %s %s\n", header.FileInfo().Mode(), header.Size, header.ModTime.Format("2006-01-02 15:04"), header.Name)
		} else {
			fmt.Fprintln(hc.Stdout, header.Name)
		}
	}
}

func tarExtract(ctx context.Context, hc portableHandlerContext, archiveFile string, useGzip, verbose bool, destDir string, only []string) error {
	tr, closer, err := tarOpen(hc, archiveFile, useGzip)
	if err != nil {
		return err
	}
	defer closer.Close()
	want := map[string]bool{}
	for _, name := range only {
		want[filepath.ToSlash(filepath.Clean(name))] = true
	}
	var total int64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		header, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return portableIOError(hc, "tar", err)
		}
		if len(want) > 0 && !want[filepath.ToSlash(filepath.Clean(header.Name))] {
			continue
		}
		target, err := portableSafeJoin(destDir, header.Name)
		if err != nil {
			return portableIOError(hc, "tar", err)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return portableIOError(hc, "tar", err)
			}
		case tar.TypeReg, tar.TypeRegA:
			total += header.Size
			if total > portableArchiveLimit {
				return portableIOError(hc, "tar", fmt.Errorf("extraction exceeds the %d byte portable limit", portableArchiveLimit))
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return portableIOError(hc, "tar", err)
			}
			mode := os.FileMode(header.Mode).Perm()
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return portableIOError(hc, "tar", err)
			}
			_, copyErr := copyWithContext(ctx, f, tr)
			closeErr := f.Close()
			if copyErr != nil {
				return portableIOError(hc, "tar", copyErr)
			}
			if closeErr != nil {
				return portableIOError(hc, "tar", closeErr)
			}
			if !header.ModTime.IsZero() {
				os.Chtimes(target, time.Now(), header.ModTime)
			}
		default:
			return portableIOError(hc, "tar", fmt.Errorf("unsupported entry type %d for %q in the portable subset (only files and directories)", header.Typeflag, header.Name))
		}
		if verbose {
			fmt.Fprintln(hc.Stderr, header.Name)
		}
	}
}

// ---------- gzip / gunzip ----------

func gzipOne(ctx context.Context, hc portableHandlerContext, name string, keep, toStdout bool, decompress bool) error {
	var in io.Reader
	var closer io.Closer
	if name == "" || name == "-" {
		in = hc.Stdin
	} else {
		f, err := os.Open(resolvePortablePath(hc.Dir, name))
		if err != nil {
			return portableIOError(hc, "gzip", err)
		}
		closer = f
		in = f
	}
	if closer != nil {
		defer closer.Close()
	}
	var out io.Writer = hc.Stdout
	var outFile *os.File
	outName := ""
	if !toStdout && name != "" && name != "-" {
		if decompress {
			outName = strings.TrimSuffix(name, ".gz")
			outName = strings.TrimSuffix(outName, ".tgz")
			if outName == name {
				outName = name + ".out"
			}
			if strings.HasSuffix(name, ".tgz") {
				outName = strings.TrimSuffix(name, ".tgz") + ".tar"
			}
		} else {
			outName = name + ".gz"
		}
		f, err := os.Create(resolvePortablePath(hc.Dir, outName))
		if err != nil {
			return portableIOError(hc, "gzip", err)
		}
		outFile = f
		out = f
	}
	var copyErr error
	if decompress {
		var gz *gzip.Reader
		gz, copyErr = gzip.NewReader(in)
		if copyErr == nil {
			_, copyErr = copyWithContext(ctx, out, gz)
			if cerr := gz.Close(); copyErr == nil {
				copyErr = cerr
			}
		}
	} else {
		gz := gzip.NewWriter(out)
		_, copyErr = copyWithContext(ctx, gz, in)
		if cerr := gz.Close(); copyErr == nil {
			copyErr = cerr
		}
	}
	if outFile != nil {
		if cerr := outFile.Close(); copyErr == nil {
			copyErr = cerr
		}
	}
	if copyErr != nil {
		return portableIOError(hc, "gzip", copyErr)
	}
	if !keep && !toStdout && name != "" && name != "-" {
		if err := os.Remove(resolvePortablePath(hc.Dir, name)); err != nil {
			return portableIOError(hc, "gzip", err)
		}
	}
	return nil
}

func portableGzipCmd(decompress bool) portableCommand {
	label := "gzip"
	if decompress {
		label = "gunzip"
	}
	return func(ctx context.Context, hc portableHandlerContext, args []string) error {
		keep, toStdout, forceDecompress := false, false, decompress
		var files []string
		for _, a := range args {
			switch {
			case a == "-k":
				keep = true
			case a == "-c" || a == "--stdout":
				toStdout = true
			case a == "-d":
				forceDecompress = true
			case a == "-f":
				// Force is accepted; files are truncated on create anyway.
			case strings.HasPrefix(a, "-") && a != "-":
				return portableUsage(hc, label, "unsupported option: "+a+" (subset: -k, -c, -d, -f)")
			default:
				files = append(files, a)
			}
		}
		if len(files) == 0 {
			files = []string{"-"}
			toStdout = true
		}
		for _, file := range files {
			if err := gzipOne(ctx, hc, file, keep, toStdout, forceDecompress); err != nil {
				return err
			}
		}
		return nil
	}
}

// ---------- zip / unzip ----------

func portableZip(ctx context.Context, hc portableHandlerContext, args []string) error {
	recurse := false
	var operands []string
	for _, a := range args {
		switch {
		case a == "-r":
			recurse = true
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "zip", "unsupported option: "+a+" (subset: -r)")
		default:
			operands = append(operands, a)
		}
	}
	if len(operands) < 2 {
		return portableUsage(hc, "zip", "usage: zip [-r] archive.zip file...")
	}
	archiveName := operands[0]
	if !strings.HasSuffix(strings.ToLower(archiveName), ".zip") {
		archiveName += ".zip"
	}
	out, err := os.Create(resolvePortablePath(hc.Dir, archiveName))
	if err != nil {
		return portableIOError(hc, "zip", err)
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	addFile := func(full, arcName string, info os.FileInfo) error {
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(arcName)
		if info.IsDir() {
			header.Name = strings.TrimSuffix(header.Name, "/") + "/"
			header.Method = zip.Store
		} else {
			header.Method = zip.Deflate
		}
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		f, err := os.Open(full)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = copyWithContext(ctx, w, f)
		return err
	}
	for _, operand := range operands[1:] {
		full := resolvePortablePath(hc.Dir, operand)
		info, err := os.Stat(full)
		if err != nil {
			return portableIOError(hc, "zip", fmt.Errorf("%s: %w", operand, err))
		}
		base := filepath.Clean(operand)
		if !info.IsDir() {
			if err := addFile(full, base, info); err != nil {
				return portableIOError(hc, "zip", err)
			}
			continue
		}
		if !recurse {
			if err := addFile(full, base, info); err != nil {
				return portableIOError(hc, "zip", err)
			}
			continue
		}
		walkErr := filepath.Walk(full, func(path string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(full, path)
			if err != nil {
				return err
			}
			arcName := base
			if rel != "." {
				arcName = filepath.Join(base, rel)
			}
			return addFile(path, arcName, fi)
		})
		if walkErr != nil {
			return portableIOError(hc, "zip", walkErr)
		}
	}
	if err := zw.Close(); err != nil {
		return portableIOError(hc, "zip", err)
	}
	return nil
}

func portableUnzip(ctx context.Context, hc portableHandlerContext, args []string) error {
	listOnly := false
	overwrite := false
	destDir := hc.Dir
	var operands []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-l":
			listOnly = true
		case a == "-o":
			overwrite = true
		case a == "-n":
			overwrite = false
		case a == "-d":
			i++
			if i >= len(args) {
				return portableUsage(hc, "unzip", "-d requires a directory")
			}
			destDir = resolvePortablePath(hc.Dir, args[i])
		case strings.HasPrefix(a, "-d") && len(a) > 2:
			destDir = resolvePortablePath(hc.Dir, a[2:])
		case strings.HasPrefix(a, "-") && a != "-":
			return portableUsage(hc, "unzip", "unsupported option: "+a+" (subset: -l, -o, -n, -d)")
		default:
			operands = append(operands, a)
		}
	}
	if len(operands) == 0 {
		return portableUsage(hc, "unzip", "usage: unzip [-l] [-o] [-d dir] archive.zip [members...]")
	}
	data, err := portableReadFiles(ctx, hc, "unzip", operands[:1])
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return portableIOError(hc, "unzip", err)
	}
	want := map[string]bool{}
	for _, name := range operands[1:] {
		want[filepath.ToSlash(filepath.Clean(name))] = true
	}
	if listOnly {
		fmt.Fprintf(hc.Stdout, "Archive:  %s\n", operands[0])
		fmt.Fprintln(hc.Stdout, "  Length      Date    Time    Name")
		fmt.Fprintln(hc.Stdout, "---------  ---------- -----   ----")
		var total int64
		count := 0
		for _, f := range zr.File {
			fmt.Fprintf(hc.Stdout, "%9d  %s %s\n", f.UncompressedSize64, f.Modified.Format("2006-01-02 15:04"), f.Name)
			total += int64(f.UncompressedSize64)
			count++
		}
		fmt.Fprintln(hc.Stdout, "---------                     -------")
		fmt.Fprintf(hc.Stdout, "%9d                     %d files\n", total, count)
		return nil
	}
	var extracted int64
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(want) > 0 && !want[filepath.ToSlash(filepath.Clean(f.Name))] {
			continue
		}
		target, err := portableSafeJoin(destDir, f.Name)
		if err != nil {
			return portableIOError(hc, "unzip", err)
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return portableIOError(hc, "unzip", err)
			}
			continue
		}
		extracted += int64(f.UncompressedSize64)
		if extracted > portableArchiveLimit {
			return portableIOError(hc, "unzip", fmt.Errorf("extraction exceeds the %d byte portable limit", portableArchiveLimit))
		}
		if !overwrite {
			if _, err := os.Stat(target); err == nil {
				fmt.Fprintf(hc.Stderr, "unzip: skipping %s (exists; use -o to overwrite)\n", f.Name)
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return portableIOError(hc, "unzip", err)
		}
		rc, err := f.Open()
		if err != nil {
			return portableIOError(hc, "unzip", err)
		}
		mode := f.FileInfo().Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			rc.Close()
			return portableIOError(hc, "unzip", err)
		}
		_, copyErr := copyWithContext(ctx, out, rc)
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return portableIOError(hc, "unzip", copyErr)
		}
		if closeErr != nil {
			return portableIOError(hc, "unzip", closeErr)
		}
	}
	return nil
}

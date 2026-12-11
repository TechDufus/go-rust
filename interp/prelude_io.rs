// std::io (and fs / env) for the native backend, in Rust over a few libc
// calls. MIR lowering maps the std types by name onto the definitions here
// (mir/lower_shim.go); nothing in this module runs in the interpreter.
pub mod __gorust_io {
    use crate::fmt;
    use crate::io::ErrorKind;

    extern "C" {
        fn gr_sys_errno() -> i32;
        fn gr_sys_strerror(code: i32, buf: *mut u8, cap: usize) -> usize;
    }

    impl ErrorKind {
        fn description(&self) -> &'static str {
            match *self {
                ErrorKind::NotFound => "entity not found",
                ErrorKind::PermissionDenied => "permission denied",
                ErrorKind::ConnectionRefused => "connection refused",
                ErrorKind::ConnectionReset => "connection reset",
                ErrorKind::HostUnreachable => "host unreachable",
                ErrorKind::NetworkUnreachable => "network unreachable",
                ErrorKind::ConnectionAborted => "connection aborted",
                ErrorKind::NotConnected => "not connected",
                ErrorKind::AddrInUse => "address in use",
                ErrorKind::AddrNotAvailable => "address not available",
                ErrorKind::NetworkDown => "network down",
                ErrorKind::BrokenPipe => "broken pipe",
                ErrorKind::AlreadyExists => "entity already exists",
                ErrorKind::WouldBlock => "operation would block",
                ErrorKind::NotADirectory => "not a directory",
                ErrorKind::IsADirectory => "is a directory",
                ErrorKind::DirectoryNotEmpty => "directory not empty",
                ErrorKind::ReadOnlyFilesystem => "read-only filesystem or storage medium",
                ErrorKind::FilesystemLoop => "filesystem loop or indirection limit (e.g. symlink loop)",
                ErrorKind::StaleNetworkFileHandle => "stale network file handle",
                ErrorKind::InvalidInput => "invalid input parameter",
                ErrorKind::InvalidData => "invalid data",
                ErrorKind::TimedOut => "timed out",
                ErrorKind::WriteZero => "write zero",
                ErrorKind::StorageFull => "no storage space",
                ErrorKind::NotSeekable => "seek on unseekable file",
                ErrorKind::QuotaExceeded => "quota exceeded",
                ErrorKind::FileTooLarge => "file too large",
                ErrorKind::ResourceBusy => "resource busy",
                ErrorKind::ExecutableFileBusy => "executable file busy",
                ErrorKind::Deadlock => "deadlock",
                ErrorKind::CrossesDevices => "cross-device link or rename",
                ErrorKind::TooManyLinks => "too many links",
                ErrorKind::InvalidFilename => "invalid filename",
                ErrorKind::ArgumentListTooLong => "argument list too long",
                ErrorKind::Interrupted => "operation interrupted",
                ErrorKind::Unsupported => "unsupported",
                ErrorKind::UnexpectedEof => "unexpected end of file",
                ErrorKind::OutOfMemory => "out of memory",
                ErrorKind::InProgress => "in progress",
                ErrorKind::Other => "other error",
                _ => "uncategorized error",
            }
        }
    }
    impl fmt::Display for ErrorKind {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.write_str(self.description())
        }
    }

    fn decode_error_kind(errno: i32) -> ErrorKind {
        match errno {
            7 => ErrorKind::ArgumentListTooLong,
            98 => ErrorKind::AddrInUse,
            99 => ErrorKind::AddrNotAvailable,
            16 => ErrorKind::ResourceBusy,
            103 => ErrorKind::ConnectionAborted,
            111 => ErrorKind::ConnectionRefused,
            104 => ErrorKind::ConnectionReset,
            35 => ErrorKind::Deadlock,
            122 => ErrorKind::QuotaExceeded,
            17 => ErrorKind::AlreadyExists,
            27 => ErrorKind::FileTooLarge,
            113 => ErrorKind::HostUnreachable,
            4 => ErrorKind::Interrupted,
            22 => ErrorKind::InvalidInput,
            21 => ErrorKind::IsADirectory,
            40 => ErrorKind::FilesystemLoop,
            2 => ErrorKind::NotFound,
            12 => ErrorKind::OutOfMemory,
            28 => ErrorKind::StorageFull,
            38 => ErrorKind::Unsupported,
            31 => ErrorKind::TooManyLinks,
            36 => ErrorKind::InvalidFilename,
            100 => ErrorKind::NetworkDown,
            101 => ErrorKind::NetworkUnreachable,
            107 => ErrorKind::NotConnected,
            20 => ErrorKind::NotADirectory,
            39 => ErrorKind::DirectoryNotEmpty,
            32 => ErrorKind::BrokenPipe,
            30 => ErrorKind::ReadOnlyFilesystem,
            29 => ErrorKind::NotSeekable,
            116 => ErrorKind::StaleNetworkFileHandle,
            110 => ErrorKind::TimedOut,
            26 => ErrorKind::ExecutableFileBusy,
            18 => ErrorKind::CrossesDevices,
            115 => ErrorKind::InProgress,
            1 | 13 => ErrorKind::PermissionDenied,
            11 => ErrorKind::WouldBlock,
            _ => ErrorKind::Uncategorized,
        }
    }

    fn os_error_string(code: i32) -> crate::string::String {
        let mut buf = [0u8; 160];
        let n = unsafe { gr_sys_strerror(code, buf.as_mut_ptr(), 160) };
        crate::string::String::from_utf8_lossy(&buf[..n]).into_owned()
    }

    enum Repr {
        Os(i32),
        Simple(ErrorKind),
        Msg(ErrorKind, &'static str),
        Custom(ErrorKind, crate::boxed::Box<dyn crate::error::Error + Send + Sync>),
    }

    // std::io::Error.
    pub struct IoError {
        repr: Repr,
    }

    impl IoError {
        pub fn new<E: Into<crate::boxed::Box<dyn crate::error::Error + Send + Sync>>>(kind: ErrorKind, error: E) -> IoError {
            IoError { repr: Repr::Custom(kind, error.into()) }
        }
        pub fn other<E: Into<crate::boxed::Box<dyn crate::error::Error + Send + Sync>>>(error: E) -> IoError {
            IoError { repr: Repr::Custom(ErrorKind::Other, error.into()) }
        }
        pub fn from_raw_os_error(code: i32) -> IoError {
            IoError { repr: Repr::Os(code) }
        }
        pub fn last_os_error() -> IoError {
            IoError { repr: Repr::Os(unsafe { gr_sys_errno() }) }
        }
        pub fn msg(kind: ErrorKind, message: &'static str) -> IoError {
            IoError { repr: Repr::Msg(kind, message) }
        }
        pub fn raw_os_error(&self) -> Option<i32> {
            match &self.repr {
                Repr::Os(c) => Some(*c),
                _ => None,
            }
        }
        pub fn kind(&self) -> ErrorKind {
            match &self.repr {
                Repr::Os(c) => decode_error_kind(*c),
                Repr::Simple(k) => *k,
                Repr::Msg(k, _) => *k,
                Repr::Custom(k, _) => *k,
            }
        }
        pub fn get_ref(&self) -> Option<&(dyn crate::error::Error + Send + Sync + 'static)> {
            match &self.repr {
                Repr::Custom(_, e) => Some(&**e),
                _ => None,
            }
        }
        pub fn into_inner(self) -> Option<crate::boxed::Box<dyn crate::error::Error + Send + Sync>> {
            match self.repr {
                Repr::Custom(_, e) => Some(e),
                _ => None,
            }
        }
    }

    impl fmt::Debug for IoError {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            match &self.repr {
                Repr::Os(code) => f
                    .debug_struct("Os")
                    .field("code", code)
                    .field("kind", &decode_error_kind(*code))
                    .field("message", &os_error_string(*code))
                    .finish(),
                Repr::Simple(kind) => f.debug_tuple("Kind").field(kind).finish(),
                Repr::Msg(kind, message) => f.debug_struct("Error").field("kind", kind).field("message", message).finish(),
                Repr::Custom(kind, error) => f.debug_struct("Custom").field("kind", kind).field("error", error).finish(),
            }
        }
    }

    impl fmt::Display for IoError {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            match &self.repr {
                Repr::Os(code) => {
                    let detail = os_error_string(*code);
                    write!(f, "{} (os error {})", detail, code)
                }
                Repr::Simple(kind) => f.write_str(kind.description()),
                Repr::Msg(_, message) => f.write_str(message),
                Repr::Custom(_, error) => fmt::Display::fmt(error, f),
            }
        }
    }

    impl crate::error::Error for IoError {}

    impl crate::convert::From<ErrorKind> for IoError {
        fn from(kind: ErrorKind) -> IoError {
            IoError { repr: Repr::Simple(kind) }
        }
    }

    extern "C" {
        fn gr_stdin_fill(out: *mut usize) -> i32;
        fn gr_stdin_consume(n: usize);
    }

    use crate::string::String;
    use crate::vec::Vec;
    type R<T> = crate::result::Result<T, IoError>;

    fn is_interrupted(e: &IoError) -> bool {
        e.kind() == ErrorKind::Interrupted
    }
    fn invalid_utf8() -> IoError {
        IoError::msg(ErrorKind::InvalidData, "stream did not contain valid UTF-8")
    }

    // ---- byte slices as readers --------------------------------------
    pub fn slice_read(s: &mut &[u8], buf: &mut [u8]) -> R<usize> {
        let amt = if buf.len() < s.len() { buf.len() } else { s.len() };
        let (a, b) = s.split_at(amt);
        buf[..amt].copy_from_slice(a);
        *s = b;
        Ok(amt)
    }
    pub fn slice_read_exact(s: &mut &[u8], buf: &mut [u8]) -> R<()> {
        if buf.len() > s.len() {
            *s = &s[s.len()..];
            return Err(IoError::msg(ErrorKind::UnexpectedEof, "failed to fill whole buffer"));
        }
        let (a, b) = s.split_at(buf.len());
        buf.copy_from_slice(a);
        *s = b;
        Ok(())
    }
    pub fn slice_fill_buf<'a>(s: &mut &'a [u8]) -> R<&'a [u8]> {
        Ok(*s)
    }
    pub fn slice_consume(s: &mut &[u8], amt: usize) {
        *s = &s[amt..];
    }

    // ---- provided Read / BufRead methods -------------------------------
    pub fn rd_read_to_end<R2>(r: &mut R2, buf: &mut Vec<u8>) -> R<usize> {
        let start = buf.len();
        let mut chunk = [0u8; 4096];
        loop {
            match r.read(&mut chunk) {
                Ok(0) => return Ok(buf.len() - start),
                Ok(n) => buf.extend_from_slice(&chunk[..n]),
                Err(e) => {
                    if !is_interrupted(&e) {
                        return Err(e);
                    }
                }
            }
        }
    }
    pub fn rd_read_to_string<R2>(r: &mut R2, buf: &mut String) -> R<usize> {
        let mut bytes = Vec::new();
        let n = rd_read_to_end(r, &mut bytes)?;
        match String::from_utf8(bytes) {
            Ok(s) => {
                buf.push_str(&s);
                Ok(n)
            }
            Err(_) => Err(invalid_utf8()),
        }
    }
    pub fn rd_read_exact<R2>(r: &mut R2, buf: &mut [u8]) -> R<()> {
        let mut done = 0usize;
        while done < buf.len() {
            match r.read(&mut buf[done..]) {
                Ok(0) => break,
                Ok(n) => done += n,
                Err(e) => {
                    if !is_interrupted(&e) {
                        return Err(e);
                    }
                }
            }
        }
        if done < buf.len() {
            Err(IoError::msg(ErrorKind::UnexpectedEof, "failed to fill whole buffer"))
        } else {
            Ok(())
        }
    }
    pub fn rd_read_until<B>(r: &mut B, delim: u8, buf: &mut Vec<u8>) -> R<usize> {
        let mut read = 0usize;
        loop {
            let (done, used) = {
                let available = match r.fill_buf() {
                    Ok(a) => a,
                    Err(e) => {
                        if is_interrupted(&e) {
                            continue;
                        }
                        return Err(e);
                    }
                };
                let mut found = available.len();
                let mut i = 0usize;
                while i < available.len() {
                    if available[i] == delim {
                        found = i;
                        break;
                    }
                    i += 1;
                }
                if found < available.len() {
                    buf.extend_from_slice(&available[..found + 1]);
                    (true, found + 1)
                } else {
                    buf.extend_from_slice(available);
                    (false, available.len())
                }
            };
            r.consume(used);
            read += used;
            if done || used == 0 {
                return Ok(read);
            }
        }
    }
    pub fn rd_read_line<B>(r: &mut B, buf: &mut String) -> R<usize> {
        let mut bytes = Vec::new();
        let n = rd_read_until(r, b'\n', &mut bytes)?;
        match String::from_utf8(bytes) {
            Ok(s) => {
                buf.push_str(&s);
                Ok(n)
            }
            Err(_) => Err(invalid_utf8()),
        }
    }
    pub fn rd_lines<B>(b: B) -> Lines<B> {
        Lines { buf: b }
    }
    pub fn rd_split<B>(b: B, delim: u8) -> Split<B> {
        Split { buf: b, delim }
    }
    pub fn rd_bytes<R2>(r: R2) -> Bytes<R2> {
        Bytes { inner: r }
    }
    pub fn rd_take<R2>(r: R2, limit: u64) -> Take<R2> {
        Take { inner: r, limit }
    }
    pub fn rd_chain<A, C>(a: A, c: C) -> Chain<A, C> {
        Chain { first: a, second: c, done_first: false }
    }

    pub struct Lines<B> {
        buf: B,
    }
    impl<B> Iterator for Lines<B> {
        type Item = R<String>;
        fn next(&mut self) -> Option<R<String>> {
            let mut buf = String::new();
            match rd_read_line(&mut self.buf, &mut buf) {
                Ok(0) => None,
                Ok(_n) => {
                    if buf.ends_with('\n') {
                        buf.pop();
                        if buf.ends_with('\r') {
                            buf.pop();
                        }
                    }
                    Some(Ok(buf))
                }
                Err(e) => Some(Err(e)),
            }
        }
    }
    pub struct Split<B> {
        buf: B,
        delim: u8,
    }
    impl<B> Iterator for Split<B> {
        type Item = R<Vec<u8>>;
        fn next(&mut self) -> Option<R<Vec<u8>>> {
            let mut buf = Vec::new();
            match rd_read_until(&mut self.buf, self.delim, &mut buf) {
                Ok(0) => None,
                Ok(_n) => {
                    if buf[buf.len() - 1] == self.delim {
                        buf.pop();
                    }
                    Some(Ok(buf))
                }
                Err(e) => Some(Err(e)),
            }
        }
    }
    pub struct Bytes<R2> {
        inner: R2,
    }
    impl<R2> Iterator for Bytes<R2> {
        type Item = R<u8>;
        fn next(&mut self) -> Option<R<u8>> {
            let mut byte = [0u8; 1];
            loop {
                match self.inner.read(&mut byte) {
                    Ok(0) => return None,
                    Ok(_) => return Some(Ok(byte[0])),
                    Err(e) => {
                        if !is_interrupted(&e) {
                            return Some(Err(e));
                        }
                    }
                }
            }
        }
    }

    pub struct Take<R2> {
        inner: R2,
        limit: u64,
    }
    impl<R2> Take<R2> {
        pub fn limit(&self) -> u64 {
            self.limit
        }
        pub fn set_limit(&mut self, limit: u64) {
            self.limit = limit;
        }
        pub fn into_inner(self) -> R2 {
            self.inner
        }
        pub fn get_ref(&self) -> &R2 {
            &self.inner
        }
        pub fn get_mut(&mut self) -> &mut R2 {
            &mut self.inner
        }
        pub fn read(&mut self, buf: &mut [u8]) -> R<usize> {
            if self.limit == 0 {
                return Ok(0);
            }
            let max = if (buf.len() as u64) < self.limit { buf.len() } else { self.limit as usize };
            let n = self.inner.read(&mut buf[..max])?;
            self.limit -= n as u64;
            Ok(n)
        }
        pub fn fill_buf(&mut self) -> R<&[u8]> {
            if self.limit == 0 {
                return Ok(&[]);
            }
            let limit = self.limit;
            let buf = self.inner.fill_buf()?;
            let cap = if (buf.len() as u64) < limit { buf.len() } else { limit as usize };
            Ok(&buf[..cap])
        }
        pub fn consume(&mut self, amt: usize) {
            let amt = if (amt as u64) < self.limit { amt } else { self.limit as usize };
            self.limit -= amt as u64;
            self.inner.consume(amt);
        }
    }

    pub struct Chain<A, C> {
        first: A,
        second: C,
        done_first: bool,
    }
    impl<A, C> Chain<A, C> {
        pub fn into_inner(self) -> (A, C) {
            (self.first, self.second)
        }
        pub fn get_ref(&self) -> (&A, &C) {
            (&self.first, &self.second)
        }
        pub fn get_mut(&mut self) -> (&mut A, &mut C) {
            (&mut self.first, &mut self.second)
        }
        pub fn read(&mut self, buf: &mut [u8]) -> R<usize> {
            if !self.done_first {
                match self.first.read(buf)? {
                    0 if !buf.is_empty() => self.done_first = true,
                    n => return Ok(n),
                }
            }
            self.second.read(buf)
        }
        pub fn fill_buf(&mut self) -> R<&[u8]> {
            if !self.done_first {
                match self.first.fill_buf()? {
                    buf if buf.is_empty() => self.done_first = true,
                    buf => return Ok(buf),
                }
            }
            self.second.fill_buf()
        }
        pub fn consume(&mut self, amt: usize) {
            if !self.done_first {
                self.first.consume(amt)
            } else {
                self.second.consume(amt)
            }
        }
    }

    // ---- standard input ------------------------------------------------
    pub struct Stdin;
    pub struct StdinLock<'a> {
        _p: crate::marker::PhantomData<&'a ()>,
    }
    pub fn stdin() -> Stdin {
        Stdin
    }
    impl Stdin {
        pub fn lock(&self) -> StdinLock<'static> {
            StdinLock { _p: crate::marker::PhantomData }
        }
        pub fn read_line(&self, buf: &mut String) -> R<usize> {
            let mut l = self.lock();
            rd_read_line(&mut l, buf)
        }
        pub fn lines(self) -> Lines<StdinLock<'static>> {
            Lines { buf: self.lock() }
        }
        pub fn read(&mut self, out: &mut [u8]) -> R<usize> {
            let mut l = self.lock();
            l.read(out)
        }
    }
    impl<'a> StdinLock<'a> {
        pub fn read(&mut self, out: &mut [u8]) -> R<usize> {
            let mut info = [0usize; 2];
            let r = unsafe { gr_stdin_fill(info.as_mut_ptr()) };
            if r != 0 {
                return Err(IoError::from_raw_os_error(r));
            }
            let n = if info[1] < out.len() { info[1] } else { out.len() };
            if n > 0 {
                let src = unsafe { crate::slice::from_raw_parts(info[0] as *const u8, n) };
                out[..n].copy_from_slice(src);
            }
            unsafe { gr_stdin_consume(n) };
            Ok(n)
        }
        pub fn fill_buf(&mut self) -> R<&[u8]> {
            let mut info = [0usize; 2];
            let r = unsafe { gr_stdin_fill(info.as_mut_ptr()) };
            if r != 0 {
                return Err(IoError::from_raw_os_error(r));
            }
            Ok(unsafe { crate::slice::from_raw_parts(info[0] as *const u8, info[1]) })
        }
        pub fn consume(&mut self, amt: usize) {
            unsafe { gr_stdin_consume(amt) }
        }
    }

    // ---- BufReader -------------------------------------------------------
    pub struct BufReader<R2> {
        inner: R2,
        buf: Vec<u8>,
        pos: usize,
        filled: usize,
    }
    impl<R2> BufReader<R2> {
        pub fn new(inner: R2) -> BufReader<R2> {
            BufReader::with_capacity(8192, inner)
        }
        pub fn with_capacity(capacity: usize, inner: R2) -> BufReader<R2> {
            BufReader { inner, buf: vec![0u8; capacity], pos: 0, filled: 0 }
        }
        pub fn get_ref(&self) -> &R2 {
            &self.inner
        }
        pub fn get_mut(&mut self) -> &mut R2 {
            &mut self.inner
        }
        pub fn into_inner(self) -> R2 {
            self.inner
        }
        pub fn buffer(&self) -> &[u8] {
            &self.buf[self.pos..self.filled]
        }
        pub fn capacity(&self) -> usize {
            self.buf.len()
        }
        pub fn read(&mut self, out: &mut [u8]) -> R<usize> {
            if self.pos == self.filled && out.len() >= self.buf.len() {
                return self.inner.read(out);
            }
            let nread = {
                let rem = self.fill_buf()?;
                let n = if rem.len() < out.len() { rem.len() } else { out.len() };
                out[..n].copy_from_slice(&rem[..n]);
                n
            };
            self.consume(nread);
            Ok(nread)
        }
        pub fn fill_buf(&mut self) -> R<&[u8]> {
            if self.pos >= self.filled {
                let n = self.inner.read(&mut self.buf[..])?;
                self.pos = 0;
                self.filled = n;
            }
            Ok(&self.buf[self.pos..self.filled])
        }
        pub fn consume(&mut self, amt: usize) {
            let p = self.pos + amt;
            self.pos = if p < self.filled { p } else { self.filled };
        }
    }

    // ---- empty / sink / repeat / copy -----------------------------------
    pub struct Empty;
    pub fn empty() -> Empty {
        Empty
    }
    impl Empty {
        pub fn read(&mut self, _buf: &mut [u8]) -> R<usize> {
            Ok(0)
        }
        pub fn fill_buf(&mut self) -> R<&[u8]> {
            Ok(&[])
        }
        pub fn consume(&mut self, _amt: usize) {}
    }
    pub struct Sink;
    pub fn sink() -> Sink {
        Sink
    }
    impl Sink {
        pub fn write(&mut self, buf: &[u8]) -> R<usize> {
            Ok(buf.len())
        }
        pub fn write_all(&mut self, _buf: &[u8]) -> R<()> {
            Ok(())
        }
        pub fn flush(&mut self) -> R<()> {
            Ok(())
        }
    }
    pub struct Repeat {
        byte: u8,
    }
    pub fn repeat(byte: u8) -> Repeat {
        Repeat { byte }
    }
    impl Repeat {
        pub fn read(&mut self, buf: &mut [u8]) -> R<usize> {
            let mut i = 0usize;
            while i < buf.len() {
                buf[i] = self.byte;
                i += 1;
            }
            Ok(buf.len())
        }
    }
    pub fn copy<R2, W>(r: &mut R2, w: &mut W) -> R<u64> {
        let mut buf = [0u8; 8192];
        let mut written = 0u64;
        loop {
            let n = match r.read(&mut buf) {
                Ok(0) => return Ok(written),
                Ok(n) => n,
                Err(e) => {
                    if is_interrupted(&e) {
                        continue;
                    }
                    return Err(e);
                }
            };
            w.write_all(&buf[..n])?;
            written += n as u64;
        }
    }
    pub fn read_to_string<R2>(mut r: R2) -> R<String> {
        let mut s = String::new();
        rd_read_to_string(&mut r, &mut s)?;
        Ok(s)
    }

    // ---- BufWriter / LineWriter --------------------------------------
    pub struct IntoInnerError<W>(W, IoError);
    impl<W> IntoInnerError<W> {
        pub fn error(&self) -> &IoError {
            &self.1
        }
        pub fn into_inner(self) -> W {
            self.0
        }
        pub fn into_error(self) -> IoError {
            self.1
        }
        pub fn into_parts(self) -> (IoError, W) {
            (self.1, self.0)
        }
    }
    impl<W> fmt::Debug for IntoInnerError<W> {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            fmt::Debug::fmt(&self.1, f)
        }
    }
    impl<W> fmt::Display for IntoInnerError<W> {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            fmt::Display::fmt(&self.1, f)
        }
    }
    impl<W> crate::error::Error for IntoInnerError<W> {}

    pub struct BufWriter<W> {
        inner: Option<W>,
        buf: Vec<u8>,
        cap: usize,
    }
    impl<W> BufWriter<W> {
        pub fn new(inner: W) -> BufWriter<W> {
            BufWriter::with_capacity(8192, inner)
        }
        pub fn with_capacity(capacity: usize, inner: W) -> BufWriter<W> {
            BufWriter { inner: Some(inner), buf: Vec::with_capacity(capacity), cap: capacity }
        }
        fn flush_buf(&mut self) -> R<()> {
            if self.buf.is_empty() {
                return Ok(());
            }
            let r = match &mut self.inner {
                Some(w) => w.write_all(&self.buf),
                None => Ok(()),
            };
            if r.is_ok() {
                self.buf.clear();
            }
            r
        }
        pub fn get_ref(&self) -> &W {
            self.inner.as_ref().unwrap()
        }
        pub fn get_mut(&mut self) -> &mut W {
            self.inner.as_mut().unwrap()
        }
        pub fn buffer(&self) -> &[u8] {
            &self.buf[..]
        }
        pub fn capacity(&self) -> usize {
            self.cap
        }
        pub fn into_inner(mut self) -> crate::result::Result<W, IntoInnerError<BufWriter<W>>> {
            match self.flush_buf() {
                Err(e) => Err(IntoInnerError(self, e)),
                Ok(()) => Ok(self.inner.take().unwrap()),
            }
        }
        pub fn write(&mut self, b: &[u8]) -> R<usize> {
            if self.buf.len() + b.len() > self.cap {
                self.flush_buf()?;
            }
            if b.len() >= self.cap {
                match &mut self.inner {
                    Some(w) => w.write(b),
                    None => Ok(0),
                }
            } else {
                self.buf.extend_from_slice(b);
                Ok(b.len())
            }
        }
        pub fn write_all(&mut self, b: &[u8]) -> R<()> {
            if self.buf.len() + b.len() > self.cap {
                self.flush_buf()?;
            }
            if b.len() >= self.cap {
                match &mut self.inner {
                    Some(w) => w.write_all(b),
                    None => Ok(()),
                }
            } else {
                self.buf.extend_from_slice(b);
                Ok(())
            }
        }
        pub fn flush(&mut self) -> R<()> {
            self.flush_buf()?;
            match &mut self.inner {
                Some(w) => w.flush(),
                None => Ok(()),
            }
        }
    }
    impl<W> Drop for BufWriter<W> {
        fn drop(&mut self) {
            if self.inner.is_some() {
                let _ = self.flush_buf();
            }
        }
    }

    pub struct LineWriter<W> {
        inner: BufWriter<W>,
    }
    impl<W> LineWriter<W> {
        pub fn new(inner: W) -> LineWriter<W> {
            LineWriter { inner: BufWriter::with_capacity(1024, inner) }
        }
        pub fn with_capacity(capacity: usize, inner: W) -> LineWriter<W> {
            LineWriter { inner: BufWriter::with_capacity(capacity, inner) }
        }
        pub fn get_ref(&self) -> &W {
            self.inner.get_ref()
        }
        pub fn get_mut(&mut self) -> &mut W {
            self.inner.get_mut()
        }
        pub fn write_all(&mut self, b: &[u8]) -> R<()> {
            let mut last = b.len();
            let mut i = b.len();
            while i > 0 {
                i -= 1;
                if b[i] == b'\n' {
                    last = i + 1;
                    break;
                }
            }
            if last == b.len() && !b.ends_with(b"\n") {
                return self.inner.write_all(b);
            }
            self.inner.write_all(&b[..last])?;
            self.inner.flush()?;
            self.inner.write_all(&b[last..])
        }
        pub fn write(&mut self, b: &[u8]) -> R<usize> {
            self.write_all(b)?;
            Ok(b.len())
        }
        pub fn flush(&mut self) -> R<()> {
            self.inner.flush()
        }
    }
}

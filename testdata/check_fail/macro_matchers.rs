// macro_rules! matchers are checked where the macro is defined (used or
// not): fragment specifiers must be known, and a fragment may only be
// followed by what its FOLLOW set allows (`expr`: `=>`, `,`, `;`; `ty` and
// `path`: also `{`, `[`, `:`, `=`, `>`, `|`, `as`, `where`, a `$b:block`,
// ...; `pat` in 2021: no `|`), counting a repetition's separator and what
// comes after it. Invocations of a rejected macro are not expanded.
#![allow(unused_macros)]
macro_rules! a { ($x:t_ty) => {} }
macro_rules! b { ($e:expr +) => {} }
macro_rules! c { ($t:ty <) => {}; ($p:pat |) => {} }
macro_rules! d { ($($t:ty)* -) => {}; ($($a:ty),* -) => {} }
macro_rules! e { ($a:expr $($b:tt)*) => {} }
macro_rules! f { ($($p:pat)|+) => {} }
// fine
macro_rules! g { ($e:expr, $t:ty => $p:pat_param | $q:pat if) => {} }
macro_rules! h { ($($t:ty)*) => {}; ($($e:expr);*) => {}; ($t:ty $b:block) => {} }
macro_rules! i { ($i:ident $l:lifetime $tt:tt $m:meta $v:vis) => {} }
macro_rules! j { (($e:expr) [$t:ty] {$p:pat}) => {} }
fn main() {
    f!(1 | 2);
}

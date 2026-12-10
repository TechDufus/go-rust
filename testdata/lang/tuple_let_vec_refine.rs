// `let (mut a, mut b) = (vec![], vec![]);` whose element types come from
// later pushes of `?`-unwrapped method results (regex-automata build_many),
// including a Vec later lent as a slice (`f(&hirs)` with `f(&[Hir])`).

#[derive(Debug, Clone)]
struct Ast(String);
#[derive(Debug)]
struct Hir(usize);
struct P;
impl P {
    fn build(&self) -> Q { Q }
}
struct Q;
impl Q {
    fn parse(&mut self, s: &str) -> Result<Ast, String> { if s.is_empty() { Err("e".into()) } else { Ok(Ast(s.into())) } }
    fn tr(&mut self, a: &Ast) -> Result<Hir, String> { Ok(Hir(a.0.len())) }
}
struct B { p: P }
impl B { fn go_loop_q(&self, ps: &[&str]) -> Result<usize, String> {
    let (mut asts, mut hirs) = (vec![], vec![]);
    for p in ps.iter() { let ast = self.p.build().parse(p)?; asts.push(ast); }
    for ast in asts.iter() { let h = self.p.build().tr(ast)?; hirs.push(h); }
    Ok(asts.len() + hirs.len() + hirs[0].0)
} }
fn take(h: &[Hir]) -> usize { h.len() }
impl B { fn go_use_slice(&self, ps: &[&str]) -> Result<usize, String> {
    let (mut asts, mut hirs) = (vec![], vec![]);
    for p in ps.iter() { let ast = self.p.build().parse(p).map_err(|e| e)?; asts.push(ast); }
    for ast in asts.iter() { let h = self.p.build().tr(ast).map_err(|e| e)?; hirs.push(h); }
    Ok(take(&hirs) + asts.len())
} }
impl B { fn go_match_push(&self, ps: &[&str]) -> Result<usize, String> {
    let (mut asts, mut hirs) = (vec![], vec![]);
    for p in ps.iter() { match self.p.build().parse(p) { Ok(a) => asts.push(a), Err(e) => return Err(e) } }
    for ast in asts.iter() { hirs.push(self.p.build().tr(ast)?); }
    Ok(hirs.len() + asts.len())
} }

fn main() {
    let b = B { p: P };
    println!("{:?} {:?}", b.go_loop_q(&["ab", "c"]), b.go_loop_q(&["", "x"]));
    println!("{:?} {:?}", b.go_use_slice(&["ab", "c"]), b.go_use_slice(&["", "x"]));
    println!("{:?} {:?}", b.go_match_push(&["ab", "c"]), b.go_match_push(&["", "x"]));
}

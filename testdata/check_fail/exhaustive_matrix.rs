//~ E0004
enum E { A, B(u8), C { x: Option<bool> } }
struct P(u8, bool);
fn ints(n: i32, b: u8, c: char, u: usize) {
    match n { 0 => {}, 1..=5 => {} }
    match n { i32::MIN..=-1 => {}, 0 => {}, 1.. => {} }
    match b { 0..=100 => {}, 101..=255 => {} }
    match b { 0..=100 => {}, 102.. => {} }
    match c { 'a'..='z' => {} }
    match c { '\0'..='\u{D7FF}' => {}, '\u{E000}'..='\u{10FFFF}' => {} }
    match u { 0.. => {} }
}
fn nested(e: E, o: Option<Option<u8>>, t: (bool, bool), p: P, r: &E) {
    match e { E::A => {}, E::B(0) => {}, E::B(_) => {}, E::C { x: None } => {} }
    match e { E::A | E::B(_) => {}, E::C { x: Some(true) } => {}, E::C { x: Some(false) | None } => {} }
    match o { Some(Some(_)) => {}, None => {} }
    match t { (true, _) => {}, (_, true) => {} }
    match t { (true, _) => {}, (false, true) => {}, (false, false) => {} }
    match p { P(0, _) => {}, P(1.., true) => {} }
    match r { E::A => {}, E::B(_) => {} }
    match r { &E::A => {}, _ => {} }
    match o { Some(x) if x.is_some() => {}, None => {} }
}
fn slices(s: &[u8], a: [bool; 2], v: &[Option<u8>]) {
    match s { [] => {}, [_] => {}, [_, _, ..] => {} }
    match s { [] => {}, [_, ..] => {} }
    match s { [0, ..] => {}, [] => {} }
    match a { [true, _] => {}, [_, true] => {} }
    match v { [.., None] => {}, [] => {} }
    match "x" { "a" => {} }
    match "x" { "a" => {}, _ => {} }
}
fn main() {}

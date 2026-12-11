use anstyle_parse::{DefaultCharAccumulator, Params, Parser, Perform};

#[derive(Default)]
struct Log(Vec<String>);

impl Perform for Log {
    fn print(&mut self, c: char) {
        self.0.push(format!("print {:?}", c));
    }
    fn execute(&mut self, byte: u8) {
        self.0.push(format!("execute {:#04x}", byte));
    }
    fn csi_dispatch(&mut self, params: &Params, inter: &[u8], ignore: bool, action: u8) {
        let ps: Vec<Vec<u16>> = params.iter().map(|p| p.to_vec()).collect();
        self.0.push(format!("csi {:?} {:?} {} {:?}", ps, inter, ignore, action as char));
    }
    fn osc_dispatch(&mut self, params: &[&[u8]], bell: bool) {
        let ps: Vec<String> = params.iter().map(|p| String::from_utf8_lossy(p).into_owned()).collect();
        self.0.push(format!("osc {:?} {}", ps, bell));
    }
    fn esc_dispatch(&mut self, inter: &[u8], ignore: bool, byte: u8) {
        self.0.push(format!("esc {:?} {} {:?}", inter, ignore, byte as char));
    }
}

fn main() {
    let input = "A\x1b[1;31mred\x1b[0m\n\x1b]0;title\x07\x1b7é\x1b[38:2:1:2:3m!";
    let mut parser = Parser::<DefaultCharAccumulator>::new();
    let mut log = Log::default();
    for b in input.bytes() {
        parser.advance(&mut log, b);
    }
    for line in &log.0 {
        println!("{}", line);
    }
    println!("{}", log.0.len());
}

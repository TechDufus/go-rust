use clap::{Parser, Subcommand, ValueEnum};

#[derive(Debug, Clone, Copy, ValueEnum)]
enum Mode {
    Fast,
    Slow,
}

#[derive(Debug, Subcommand)]
enum Cmd {
    Add { a: i32, b: i32 },
    Greet {
        #[arg(short, long, default_value = "world")]
        name: String,
    },
}

#[derive(Debug, Parser)]
#[command(name = "probe")]
struct Cli {
    #[arg(short, long, action = clap::ArgAction::Count)]
    verbose: u8,
    #[arg(long, value_enum, default_value_t = Mode::Fast)]
    mode: Mode,
    #[command(subcommand)]
    cmd: Cmd,
}

fn main() {
    let c = Cli::parse_from(["probe", "-vv", "--mode", "slow", "add", "2", "40"]);
    println!("{:?}", c);
    if let Cmd::Add { a, b } = c.cmd {
        println!("sum {}", a + b);
    }
    let g = Cli::parse_from(["probe", "greet", "-n", "rust"]);
    println!("{:?} {:?} {}", g.cmd, g.mode, g.verbose);
    let e = Cli::try_parse_from(["probe", "nope"]).unwrap_err();
    println!("{:?}", e.kind());
}

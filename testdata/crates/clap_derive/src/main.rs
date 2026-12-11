use clap::{Args, CommandFactory, FromArgMatches, Parser, Subcommand, ValueEnum};

/// Probe for derive macros.
#[derive(Parser, Debug)]
#[command(name = "tool", version = "9.9.9", about = "derive probe", long_about = None)]
struct Cli {
    /// Input files
    #[arg(short, long = "input", required = true)]
    inputs: Vec<String>,
    /// Output level
    #[arg(short = 'l', long, value_enum, default_value_t = Level::Info)]
    level: Level,
    #[arg(short, long, value_name = "N", default_value_t = 4, value_parser = clap::value_parser!(u8).range(1..=16))]
    jobs: u8,
    #[arg(long = "dry-run")]
    dry_run: bool,
    #[arg(long, num_args = 0..=1, default_missing_value = "auto")]
    color: Option<String>,
    #[command(flatten)]
    net: Net,
    #[command(subcommand)]
    cmd: Option<Cmd>,
}

#[derive(Args, Debug)]
struct Net {
    #[arg(long, default_value = "localhost")]
    host: String,
    #[arg(long, default_value_t = 8080)]
    port: u16,
}

#[derive(Subcommand, Debug)]
enum Cmd {
    /// Build things
    Build {
        #[arg(short, long)]
        release: bool,
        targets: Vec<String>,
    },
    #[command(alias = "rm")]
    Remove { name: String },
    #[command(subcommand)]
    Config(ConfigCmd),
}

#[derive(Subcommand, Debug)]
enum ConfigCmd {
    Get { key: String },
    Set { key: String, value: String },
}

#[derive(ValueEnum, Clone, Copy, Debug, PartialEq, Eq)]
enum Level {
    Quiet,
    Info,
    #[value(name = "very-loud", alias = "loud")]
    VeryLoud,
}

fn main() {
    let c = Cli::parse_from(["tool", "-i", "a.rs", "-ib.rs", "-l", "loud", "-j", "8", "--color", "--dry-run", "build", "-r", "x", "y"]);
    println!("{:#?}", c);
    let c = Cli::parse_from(["tool", "-if", "--port=1", "rm", "thing"]);
    println!("{:?} {:?} {}", c.cmd, c.net, c.jobs);
    let c = Cli::parse_from(["tool", "-i", "f", "config", "set", "k", "v"]);
    println!("{:?}", c.cmd);
    for args in [
        vec!["tool"],
        vec!["tool", "-i", "f", "-j", "0"],
        vec!["tool", "-i", "f", "-l", "silent"],
        vec!["tool", "-i", "f", "config"],
        vec!["tool", "-i", "f", "--nope"],
    ] {
        match Cli::try_parse_from(&args) {
            Ok(c) => println!("ok {:?}", c),
            Err(e) => println!("{:?}", e.kind()),
        }
    }
    println!("{:?}", Level::value_variants());
    println!("{:?}", Level::VeryLoud.to_possible_value().map(|v| v.get_name().to_string()));
    println!("{:?} {:?}", Level::from_str("LOUD", true), Level::from_str("LOUD", false).is_err());
    let cmd = Cli::command();
    println!("{}", cmd.get_name());
    println!("{:?}", cmd.get_subcommands().map(|s| s.get_name().to_string()).collect::<Vec<_>>());
    println!("{}", cmd.get_arguments().count());
    let m = Cli::command().get_matches_from(["tool", "-iz"]);
    let c = Cli::from_arg_matches(&m).unwrap();
    println!("{:?}", c.inputs);
    println!("{}", Cli::command().render_help());
}

use clap_builder::{Arg, ArgAction, Command};

fn cli() -> Command {
    Command::new("prog")
        .version("1.2.3")
        .about("builder probe")
        .arg(Arg::new("name").short('n').long("name").value_name("NAME").help("who"))
        .arg(Arg::new("verbose").short('v').action(ArgAction::Count))
        .arg(Arg::new("flag").long("flag").action(ArgAction::SetTrue))
        .arg(Arg::new("files").num_args(0..).trailing_var_arg(true))
        .subcommand(Command::new("sub").arg(Arg::new("n").long("n").value_parser(clap_builder::value_parser!(u32)).default_value("7")))
}

fn main() {
    let m = cli().get_matches_from(["prog", "-vv", "--name", "bob", "--flag", "a.txt", "b.txt"]);
    println!("{:?}", m.get_one::<String>("name"));
    println!("{}", m.get_count("verbose"));
    println!("{}", m.get_flag("flag"));
    println!("{:?}", m.get_many::<String>("files").unwrap().collect::<Vec<_>>());
    let m = cli().get_matches_from(["prog", "sub"]);
    let (name, sub) = m.subcommand().unwrap();
    println!("{} {:?}", name, sub.get_one::<u32>("n"));
    let m = cli().get_matches_from(["prog", "sub", "--n=42"]);
    println!("{:?}", m.subcommand_matches("sub").unwrap().get_one::<u32>("n"));
    for args in [vec!["prog", "--bogus"], vec!["prog", "sub", "--n", "xx"], vec!["prog", "--name"]] {
        let e = cli().try_get_matches_from(args).unwrap_err();
        println!("{:?}", e.kind());
    }
    println!("{}", cli().render_usage());
    let help = cli().render_help().to_string();
    println!("{}", help);
    println!("{}", cli().render_version());
    println!("{}", cli().get_arguments().count());
}

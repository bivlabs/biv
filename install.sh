#!/bin/sh
set -eu
pin='@BIV_INVENTORY_SHA256@'
case "$pin" in @*) pin=${BIV_INVENTORY_SHA256:-} ;; esac
export BIV_INSTALL_PIN="$pin"

/usr/bin/perl - "$@" <<'INSTALL'
use strict;
use warnings FATAL => 'all';
use Digest::SHA;
use Fcntl qw(:flock);
use File::Basename qw(basename dirname);
use File::Copy qw(copy);
use File::Path qw(make_path);
use File::Temp;
use JSON::PP qw(decode_json);
use POSIX qw(uname);

sub read_bytes {
    my ($path) = @_;
    open my $f, '<:raw', $path or die "$path: $!\n";
    local $/;
    return scalar <$f>;
}
sub sha {
    open my $f, '<:raw', $_[0] or die "$_[0]: $!\n";
    return Digest::SHA->new(256)->addfile($f)->hexdigest;
}
sub put {
    my ($dest, $bytes, $mode) = @_;
    open my $f, '>:raw', $dest or die "$dest: $!\n";
    print {$f} $bytes or die "$dest: $!\n";
    close $f or die "$dest: $!\n";
    chmod $mode, $dest or die "$dest: $!\n";
}
my %words = (
    title     => ['Biv · Installer', 'Biv · 설치'],
    listed    => ['Checked the release list', '받을 목록을 확인했어요'],
    fetching  => ['Downloading Biv (%s MB)…', 'Biv를 받는 중이에요 (%s MB)…'],
    fetched   => ['Downloaded · contents and signature checked', '받았어요 · 내용과 서명을 확인했어요'],
    copied    => ['Contents and signature checked', '내용과 서명을 확인했어요'],
    installed => ['Installed in %s', '%s에 설치했어요'],
    path      => ['New terminal windows can run biv', '새 터미널 창부터 biv 명령을 쓸 수 있어요'],
    on_path   => ['Terminal windows can already run biv', 'biv 명령은 이미 쓸 수 있어요'],
    setup     => ['Getting Biv ready…', '이어서 Biv를 준비해요…'],
);
sub preferred_language {
    my $pid = open(my $out, '-|') // return '';
    if (!$pid) {
        open STDERR, '>', '/dev/null';
        { no warnings; exec '/usr/bin/defaults', 'read', '-g', 'AppleLanguages' }
        POSIX::_exit(127);
    }
    my $text = eval {
        local $SIG{ALRM} = sub { die "timeout\n" };
        alarm 2;
        local $/;
        my $read = <$out> // '';
        alarm 0;
        $read;
    } // do { kill 'KILL', $pid; '' };
    close $out;
    return '' if $?;
    $text =~ s/\A\s+|\s+\z//g;
    $text =~ /\A\((.*)\)\z/s or return '';
    my ($head) = (split /,/, $1, 2)[0] // '';
    $head =~ s/\A\s+|\s+\z//g;
    $head =~ s/\A"+|"+\z//g;
    return $head;
}
sub korean {
    my $first = $ENV{BIV_INSTALL_LANG} // '';
    $first = preferred_language() if $first eq '';
    $first = $ENV{LC_ALL} // '' if $first eq '';
    $first = $ENV{LANG} // '' if $first eq '';
    return lc($first) =~ /\Ako/ ? 1 : 0;
}
my $undo = @ARGV == 1 && $ARGV[0] eq '--undo';
my $source;
if (@ARGV == 2 && $ARGV[0] eq '--source') {
    $source = $ARGV[1];
    -d $source or die "No release directory: $source\n";
} elsif (@ARGV && !$undo) { die "Usage: install.sh [--source DIR | --undo]\n" }
my ($system, undef, undef, undef, $machine) = uname();
$system eq 'Darwin' or die "This installer requires macOS.\n";
my $arch = {arm64 => 'arm64', x86_64 => 'amd64'}->{$machine} or die "Unsupported processor.\n";
my $home = $ENV{HOME};
my $bin = $ENV{BIV_INSTALL_DIR} // "$home/.biv/bin";
$bin =~ m{\A/[^:\r\n]*\z} or die "Expected an absolute install directory without a PATH separator.\n";
my $shell = basename($ENV{SHELL} // '/bin/zsh');
my $profile;
if ($shell eq 'zsh') { $profile = ($ENV{ZDOTDIR} // $home).'/.zprofile' }
elsif ($shell eq 'bash') {
    ($profile) = grep { -e $_ || -l $_ } map { "$home/$_" } qw(.bash_profile .bash_login .profile);
    $profile //= "$home/.bash_profile";
} elsif ($shell eq 'sh') { $profile = "$home/.profile" }
else { die "Unsupported login shell: $shell\n" }

open my $profile_lock, '<', dirname($profile) or die "$profile: $!\n";
flock $profile_lock, LOCK_EX|LOCK_NB or die "Another installation is active.\n";
my $existing = -e $profile;
!-l $profile && (!$existing || -f $profile) or die "Not a regular login file: $profile\n";
my $before = $existing ? read_bytes($profile) : '';
my $quoted = $bin =~ s/'/'\\''/gr;
my $start = '# >>> Biv installer PATH >>>';
my $end = '# <<< Biv installer PATH <<<';
my $block = "\n$start\nexport PATH='$quoted':\"\$PATH\"\n$end\n";
my $after = $before;
if (index($before, $start) >= 0 || index($before, $end) >= 0) {
    $after =~ s/\Q$block\E// or die "Existing Biv PATH block differs; leaving it alone.\n";
    index($after, $start) < 0 && index($after, $end) < 0 or die "Ambiguous Biv PATH blocks.\n";
    $after = $before unless $undo;
} elsif (!$undo) { $after .= $block }
exit 0 if $undo && $after eq $before;
my $ko = $undo ? 0 : korean();
my $colour = -t STDOUT && ($ENV{NO_COLOR} // '') eq '' && ($ENV{TERM} // '') ne '' && $ENV{TERM} ne 'dumb';
sub paint { $colour ? "\e[$_[0]m$_[1]\e[0m" : $_[1] }
sub done { print '  ', paint(32, '✓'), ' ', sprintf($words{$_[0]}[$ko], @_[1 .. $#_]), "\n" }
sub starting { print '  ', paint(2, '→ '.sprintf($words{$_[0]}[$ko], @_[1 .. $#_])), "\n" }
my $rcstage = File::Temp->newdir('.biv-profile-XXXXXXXX', DIR => dirname($profile));
my $rcnew = "$rcstage/profile";
if ($before ne $after) { put($rcnew, $after, $existing ? (stat($profile))[2] & 0777 : 0600) }
if ($undo) { rename $rcnew, $profile or die "$profile: $!\n"; exit 0 }
$| = 1;
my ($brand, $title) = split / /, $words{title}[$ko], 2;
print paint(1, $brand), paint(2, " $title"), "\n", paint(2, '─' x 32), "\n";

my $pin = $ENV{BIV_INSTALL_PIN};
$pin =~ /\A[0-9a-f]{64}\z/ or die "The installer needs its independent inventory SHA-256 pin.\n";
my $volume = $bin;
while (!-d $volume) {
    !-e $volume && !-l $volume or die "Not an install directory: $volume\n";
    $volume = dirname($volume);
}
open my $bin_lock, '<', $volume or die "$volume: $!\n";
my @bin_stat = stat($bin_lock);
my @profile_stat = stat($profile_lock);
if ($bin_stat[0] != $profile_stat[0] || $bin_stat[1] != $profile_stat[1]) {
    flock $bin_lock, LOCK_EX|LOCK_NB or die "Another installation is active.\n";
}
my $stage = File::Temp->newdir('.biv-install-XXXXXXXX', DIR => $volume);
my $base = ($ENV{BIV_INSTALL_BASE} // 'https://github.com/bivlabs/biv').'/releases/latest/download';
sub fetch {
    my ($name) = @_;
    my $out = "$stage/$name";
    if (defined $source) { copy("$source/$name", $out) or die "$name: $!\n" }
    else { system('/usr/bin/curl', '-qfsSL', '--proto', '=https', '-o', $out, '--', "$base/$name") == 0 or die "$name: download failed\n" }
    return $out;
}
my $manifest = fetch('inventory.json');
-s $manifest <= 1024*1024 && sha($manifest) eq $pin or die "Inventory does not match installer pin.\n";
done('listed');
my $inv = decode_json(read_bytes($manifest));
my @release = qw(biv biv-core biv-computer biv-video);
$arch eq 'arm64' or die "This release is for Macs with Apple silicon.\n";
my @assets = map { "${_}_darwin_arm64.tar.gz" } @release;
@{$inv->{entries}} == @assets && !@{$inv->{unexpected_archives} // []} or die "Incomplete release inventory.\n";
if (!defined $source) {
    my $bytes = 0;
    $bytes += $_->{archive_size} for @{$inv->{entries}};
    my $mb = int($bytes / 1_000_000 + 0.5);
    starting('fetching', $mb < 1 ? 1 : $mb);
}
my (%programs, $team);
for my $i (0 .. $#assets) {
    my $e = $inv->{entries}[$i];
    my ($name, $cpu, $asset) = @{$e}{qw(program target_arch archive)};
    $asset eq $assets[$i] && $asset eq "${name}_darwin_${cpu}.tar.gz"
        && $e->{macho_arch} eq $cpu && $e->{class} eq 'release' && $e->{reason} eq 'ok'
        && $e->{member} eq $name or die "Invalid release record: $asset\n";
    my $sig = $e->{signature};
    $team //= $sig->{team_id} // '';
    ref($sig->{authorities}) eq 'ARRAY' && $team =~ /\A[A-Z0-9]{10}\z/ && ($sig->{team_id} // '') eq $team
        && $sig->{intact} && $sig->{verified_developer_id_application} && $sig->{hardened_runtime}
        && ($sig->{identifier} // '') eq $name && ($sig->{authorities}[0] // '') =~ /^Developer ID Application: /
        or die "Not signed by the expected publisher: $asset\n";
    if ($name ne 'biv-computer' && $name ne 'biv-video') {
        my $module = 'github.com/bivlabs/biv'.($name eq 'biv-core' ? '/core' : '');
        $e->{go}{command} eq "$module/cmd/$name" or die "Invalid program record: $asset\n";
    }
    my $path = fetch($asset);
    -s $path == $e->{archive_size} && sha($path) eq $e->{archive_sha256} or die "Archive mismatch: $asset\n";
    my $dir = "$stage/$name-$cpu";
    mkdir $dir, 0700 or die "$dir: $!\n";
    system('/usr/bin/tar', '-xzf', $path, '-C', $dir, '--', $name) == 0 or die "Cannot extract $asset\n";
    my $file = "$dir/$name";
    -f $file && !-l $file && sha($file) eq $e->{member_sha256} or die "Executable mismatch: $asset\n";
    $programs{$name} = [$file, $e->{member_sha256}];
}
done(defined $source ? 'copied' : 'fetched');

my @changes;
sub prepare {
    my ($new, $live, $backup) = @_;
    !-l $live && (!-e $live || -f $live) or die "Not a regular file: $live\n";
    if (-e $live) { link $live, $backup or die "Cannot keep $live: $!\n" }
    push @changes, [$new, $live, $backup];
}
for my $name (qw(biv-core biv-computer biv-video biv)) {
    my ($file, $hash) = @{$programs{$name}};
    chmod 0755, $file or die "$file: $!\n";
    my $live = "$bin/$name";
    next if !-l $live && -f $live && -x $live && sha($live) eq $hash;
    prepare($file, $live, "$stage/old-$name");
}
if (-l $profile || (-e $profile ? !$existing || read_bytes($profile) ne $before : $existing)) {
    die "The login file changed during verification; leaving it alone.\n";
}
prepare($rcnew, $profile, "$rcstage/old") if $before ne $after;
my (@done, @created);
{
    local @SIG{qw(INT HUP TERM)} = ('IGNORE') x 3;
    eval {
        @created = make_path($bin);
        for my $c (@changes) {
            die "Stopped before $c->[1].\n" if @done == ($ENV{BIV_INSTALL_TEST_STOP_AFTER} // -1);
            rename $c->[0], $c->[1] or die "$c->[1]: $!\n";
            push @done, $c;
        }
        1;
    } or do {
        my $err = $@;
        for my $c (reverse @done) {
            my (undef, $live, $backup) = @$c;
            my $ok = -e $backup ? rename($backup, $live) : unlink($live);
            if (!$ok) {
                $rcstage->unlink_on_destroy(0);
                $stage->unlink_on_destroy(0);
                $err .= "Rollback failed for $live; backup: $backup: $!\n";
            }
        }
        for my $dir (reverse @created) { rmdir $dir or $err .= "Cannot remove $dir: $!\n" }
        die $err;
    };
}
(my $home_dir = $home) =~ s{/+\z}{};
my $shown = $home_dir ne '' && index("$bin/", "$home_dir/") == 0 ? '~'.substr($bin, length $home_dir) : $bin;
done('installed', $shown);
done($before ne $after ? 'path' : 'on_path');
if (($ENV{BIV_INSTALL_NO_SETUP} // '') eq '') { starting('setup'); print "\n" }
INSTALL
[ "${1:-}" != --undo ] || exit 0
dir=${BIV_INSTALL_DIR:-$HOME/.biv/bin}
if [ -n "${BIV_INSTALL_NO_SETUP:-}" ]; then
	printf 'next: run biv setup\n'
	exit 0
fi
if [ "${1:-}" = --source ]; then
	export BIV_SETUP_SOURCE="$2" BIV_SETUP_INSTALLER="$0" BIV_SETUP_BIN="$dir"
fi
set -- setup
export BIV_SETUP_FROM_INSTALLER=1
if [ "${BIV_SETUP_AFTER_REPAIR:-}" = 1 ]; then
	set -- "$@" --repair
fi
if [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
	exec "$dir/biv" "$@" </dev/tty
fi
exec "$dir/biv" "$@" --no-input

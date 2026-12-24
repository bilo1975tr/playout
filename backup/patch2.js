const fs = require('fs');
let code = fs.readFileSync('Forms/MainForm.cs', 'utf8');

// Replace lstPlaylist usages
code = code.replace(/lstPlaylist\.SelectedIndex \+ 1/g, 'GetPlaylistSelectedIndex() + 1');
code = code.replace(/lstPlaylist\.SelectedIndex != -1/g, 'GetPlaylistSelectedIndex() != -1');
code = code.replace(/lstPlaylist\.SelectedIndex/g, 'GetPlaylistSelectedIndex()');

code = code.replace(/lstPlaylist\.Items\.Count/g, '_playlistItems.Count');

code = code.replace(/lstPlaylist\.Items\[([a-zA-Z0-9_]+)\] as PlaylistItem/g, '_playlistItems[$1]');
code = code.replace(/lstPlaylist\.Items\[([a-zA-Z0-9_]+)\]/g, '_playlistItems[$1]');

code = code.replace(/lstPlaylist\.Items\.Add\(([^)]+)\);/g, '_playlistItems.Add($1); RefreshPlaylistUi();');
code = code.replace(/lstPlaylist\.Items\.Insert\(([^,]+),([^)]+)\);/g, '_playlistItems.Insert($1, $2); RefreshPlaylistUi();');
code = code.replace(/lstPlaylist\.Items\.RemoveAt\(([^)]+)\);/g, '_playlistItems.RemoveAt($1); RefreshPlaylistUi();');
code = code.replace(/lstPlaylist\.Items\.Clear\(\);/g, '_playlistItems.Clear(); RefreshPlaylistUi();');
code = code.replace(/lstPlaylist\.Items\.IndexOf\(([^)]+)\)/g, '_playlistItems.IndexOf($1)');

code = code.replace(/lstPlaylist\.ContextMenuStrip = menuPlaylist;/g, 'dgvPlaylist.ContextMenuStrip = menuPlaylist;');
code = code.replace(/grpPlay\.Controls\.Add\(lstPlaylist\);/g, 'grpPlay.Controls.Add(dgvPlaylist);');
code = code.replace(/foreach \(PlaylistItem item in lstPlaylist\.Items\)/g, 'foreach (PlaylistItem item in _playlistItems)');

code = code.replace(/int playingIndex = _currentItem != null \? lstPlaylist\.Items\.IndexOf\(_currentItem\) : -1;/g, 'int playingIndex = _currentItem != null ? _playlistItems.IndexOf(_currentItem) : -1;');

fs.writeFileSync('Forms/MainForm.cs', code);

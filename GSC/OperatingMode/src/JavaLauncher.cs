using System;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Text;
using System.Text.RegularExpressions;
using Microsoft.Win32.SafeHandles;

namespace GmsMode
{
    internal static class JavaLauncher
    {
        static readonly StringComparer CI = StringComparer.OrdinalIgnoreCase;
        internal static string[] CommonFiles()
        {
            return new[] { Environment.GetFolderPath(Environment.SpecialFolder.CommonProgramFiles),
                Environment.GetFolderPath(Environment.SpecialFolder.CommonProgramFilesX86) };
        }

        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
        static extern SafeFileHandle CreateFile(string path, uint access, uint share, IntPtr security,
            uint creation, uint flags, IntPtr template);
        [DllImport("kernel32.dll", SetLastError=true)]
        static extern bool DeviceIoControl(SafeFileHandle handle, uint control, IntPtr input, uint inputLength,
            [Out] byte[] output, int outputLength, out int returned, IntPtr overlapped);

        // Read the mount-point substitute name, not the display name. Opening the
        // reparse point itself avoids following an arbitrary / network junction.
        static string JunctionTarget(string directory)
        {
            using (var handle=CreateFile(directory,0,7,IntPtr.Zero,3,0x02200000,IntPtr.Zero))
            {
                if (handle.IsInvalid) return null;
                var bytes=new byte[16384];
                int size;
                if (!DeviceIoControl(handle,0x900A8,IntPtr.Zero,0,bytes,bytes.Length,out size,IntPtr.Zero) ||
                    size<16 || BitConverter.ToUInt32(bytes,0)!=0xA0000003u) return null;
                int offset=BitConverter.ToUInt16(bytes,8), length=BitConverter.ToUInt16(bytes,10);
                if (length==0 || ((offset | length)&1)!=0 || 16+offset+length>size) return null;
                string target=Encoding.Unicode.GetString(bytes,16+offset,length);
                return target.StartsWith(@"\??\",StringComparison.Ordinal) ? WindowsOwnership.Local(target.Substring(4),null) : null;
            }
        }

        static string OracleImage(string exe, string[] commonFiles)
        {
            string dir=Path.GetDirectoryName(exe);
            string vendor=Path.GetDirectoryName(dir);
            if (vendor==null) return null;
            foreach (string common in commonFiles)
            {
                if (String.IsNullOrEmpty(common) || !CI.Equals(vendor,Path.Combine(common,@"Oracle\Java"))) continue;
                if (!WindowsOwnership.PlainPath(vendor)) return null;
                string name=Path.GetFileName(dir);
                if (CI.Equals(name,"javapath") || CI.Equals(name,"java8path"))
                {
                    string target=JunctionTarget(dir);
                    if (target==null || !CI.Equals(Path.GetDirectoryName(target),vendor) ||
                        !Regex.IsMatch(Path.GetFileName(target),"^"+name+@"_target_[0-9]+\z",RegexOptions.IgnoreCase)) return null;
                    dir=target;
                }
                else if (!Regex.IsMatch(name,@"^java(?:8)?path_target_[0-9]+\z",RegexOptions.IgnoreCase)) return null;
                string image=Path.Combine(dir,Path.GetFileName(exe));
                if (!WindowsOwnership.PlainPath(image) || !File.Exists(image)) return null;
                var version=FileVersionInfo.GetVersionInfo(image);
                bool window=CI.Equals(Path.GetFileName(exe),"javaw.exe");
                if (CI.Equals(version.CompanyName,"Oracle Corporation") &&
                    (version.FileDescription ?? "").IndexOf("Java",StringComparison.OrdinalIgnoreCase)>=0 &&
                    (window ? CI.Equals(version.OriginalFilename,"shimwindow.exe") || CI.Equals(version.OriginalFilename,"shimwindows.exe") :
                        CI.Equals(version.OriginalFilename,"shimconsole.exe"))) return image;
            }
            return null;
        }

        static string JavaPath(string input)
        {
            string path=WindowsOwnership.Local(input,null);
            return path!=null && (CI.Equals(Path.GetFileName(path),"java.exe") || CI.Equals(Path.GetFileName(path),"javaw.exe")) ? path : null;
        }
        internal static bool IsShim(string input, string[] commonFiles)
        {
            string exe=JavaPath(input);
            return exe!=null && OracleImage(exe,commonFiles)!=null;
        }
        internal static string Image(string input, string[] commonFiles)
        {
            string exe=JavaPath(input);
            if (exe==null) return null;
            string shim=OracleImage(exe,commonFiles);
            if (shim!=null) return shim;
            if (!WindowsOwnership.PlainPath(exe) || !File.Exists(exe)) return null;
            var version=FileVersionInfo.GetVersionInfo(exe);
            return CI.Equals(version.OriginalFilename,Path.GetFileName(exe)) &&
                Regex.IsMatch(version.FileDescription ?? "",@"Java|OpenJDK",RegexOptions.IgnoreCase) ? exe : null;
        }
    }
}

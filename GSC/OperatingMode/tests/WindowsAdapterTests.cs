using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Runtime.InteropServices;
using System.Xml;
using Microsoft.Win32;
using Microsoft.CSharp;
using System.CodeDom.Compiler;

namespace GmsMode
{
    // These tests use a fresh, non-startup registry key and sandbox directories.
    // Scheduler definitions are edited in memory and never registered with Windows.
    internal static class WindowsAdapterTests
    {
        static int checkedCases;
        static void Check(bool ok,string description)
        {
            if (!ok) throw new Exception(description);
            ++checkedCases; Console.WriteLine("PASS "+description);
        }
        static bool Refused(Action action) { try { action(); return false; } catch (InvalidDataException) { return true; } }
        static string Q(string value) { return "\""+value+"\""; }
        [STAThread] public static int Main(string[] args)
        {
            if (args.Length!=1 || !Directory.Exists(args[0])) return 2;
            string box=Path.Combine(Path.GetFullPath(args[0]),"windows-adapters-"+Guid.NewGuid().ToString("N"));
            string baseKey=@"Software\GmsOperatingModeTest-"+Guid.NewGuid().ToString("N");
            Directory.CreateDirectory(box);
            try
            {
                string install=Directory.CreateDirectory(Path.Combine(box,"Program Files","GSC")).FullName;
                string host=Path.Combine(install,"GeumyiServerHost.exe");
                File.WriteAllText(host,"inert QA file"); // never executed
                string startup=Directory.CreateDirectory(Path.Combine(box,"menuA","test-startup")).FullName;
                string common=Directory.CreateDirectory(Path.Combine(box,"menuB","test-startup")).FullName;
                var adapters=new WindowsEntries(new[]{install},baseKey+"\\",startup,common);
                var notes=new List<string>();
                var entries=new List<Entry>();
                string cmd=Q(host)+" --service";
                using (RegistryKey k=Registry.CurrentUser.CreateSubKey(baseKey+"\\Run"))
                {
                    k.SetValue("fixture",cmd,RegistryValueKind.ExpandString);
                    k.SetValue("unrelated","notepad.exe "+Q(host),RegistryValueKind.String);
                    k.SetValue("fake cmd","cmd.exe /c echo "+Q(host),RegistryValueKind.String);
                    k.SetValue("opaque","cmd.exe /c C:\\Ops\\launch.cmd",RegistryValueKind.String);
                    string[] ordinary={"Drive","OneDrive","Logitech","Tailscale","ProtonVPN","Medal","TranslucentTB","카카오톡"};
                    foreach (string name in ordinary)
                        k.SetValue(name,Q(Path.Combine(box,name+".exe"))+" --label GMS",RegistryValueKind.String);
                    adapters.ScanRun(entries,notes);
                    Check(entries.Count==1 && entries[0].Kind=="Run","Run parser filters misleading arguments and deduplicates shared HKCU views");
                    Check(notes.Any(x=>x.Contains("opaque")),"unnamed opaque script launcher flagged in review notes without exposing arguments");
                    Entry e=entries.Single();
                    Check(adapters.Read(e)==e.Before,"Run baseline read");
                    adapters.Write(e,e.After);
                    Check(k.GetValue("fixture")==null && k.GetValue("unrelated")!=null,"only the approved value is removed");
                    adapters.Write(e,e.After);
                    k.SetValue("fixture","foreign executable");
                    Check(Refused(()=>adapters.Write(e,e.Before)) && (string)k.GetValue("fixture")=="foreign executable","foreign replacement blocks restore");
                    k.DeleteValue("fixture");
                    adapters.Write(e,e.Before);
                    Check(k.GetValueKind("fixture")==RegistryValueKind.ExpandString && (string)k.GetValue("fixture",null,RegistryValueOptions.DoNotExpandEnvironmentNames)==cmd,"exact data and registry type restored");
                    Check(ordinary.All(name=>(string)k.GetValue(name)==Q(Path.Combine(box,name+".exe"))+" --label GMS" &&
                        k.GetValueKind(name)==RegistryValueKind.String),"all eight ordinary startup fixture values and types survive the full apply/restore cycle");
                }
                string lnk=Path.Combine(startup,"fixture.lnk");
                dynamic shell=Activator.CreateInstance(Type.GetTypeFromProgID("WScript.Shell",true));
                dynamic shortcut=shell.CreateShortcut(lnk);
                try { shortcut.TargetPath=host; shortcut.Arguments="--service"; shortcut.Save(); }
                finally { Marshal.ReleaseComObject(shortcut); Marshal.ReleaseComObject(shell); }
                string original=WindowsEntries.FileHash(lnk);
                string foreign=Path.Combine(startup,"foreign.cmd"); File.WriteAllText(foreign,"rem inert");
                entries.Clear(); adapters.ScanStartup(entries,notes);
                Check(entries.Count==1 && entries[0].Kind=="Startup","shortcut identity and unknown startup file exclusion");
                var entry=entries.Single();
                adapters.Write(entry,entry.After); adapters.Write(entry,entry.After);
                Check(!File.Exists(lnk) && File.Exists(foreign),"startup file parked outside startup folder");
                File.WriteAllText(lnk,"another file");
                Check(Refused(()=>adapters.Write(entry,entry.Before)) && File.ReadAllText(lnk)=="another file","startup filename collision blocks restore");
                File.Delete(lnk);
                adapters.Write(entry,entry.Before);
                Check(WindowsEntries.FileHash(lnk)==original,"startup .lnk restores byte-for-byte");
                TestApproval(baseKey,install,startup,common,cmd,lnk);
                string proxy=Directory.CreateDirectory(Path.Combine(box,"proxy")).FullName;
                string java=Path.Combine(box,"java.exe"); File.WriteAllText(java,"inert");
                File.WriteAllText(Path.Combine(proxy,"velocity.jar"),"inert");
                File.WriteAllText(Path.Combine(proxy,"velocity.toml"),"inert");
                var owner=new WindowsOwnership(new[]{proxy});
                Check(owner.Target(java,new[]{"-jar","velocity.jar"},proxy)==null,"unrelated executable named java.exe excluded");
                string jdir=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles),"Java");
                string jvm=Directory.Exists(jdir)?Directory.GetFiles(jdir,"java.exe",SearchOption.AllDirectories).FirstOrDefault():null;
                if (jvm!=null)
                {
                    Check(owner.Target(jvm,new[]{"-Xms256M","-Xmx512M","-jar","velocity.jar"},proxy)==Path.Combine(proxy,"velocity.jar"),"Day10 jar resolved with scheduler working directory");
                    Check(owner.Target(jvm,new[]{"-jar","velocity.jar"},box)==null,"java outside supported proxy directory excluded");
                    Check(owner.Target(jvm,new[]{"-javaagent:other","-jar","velocity.jar"},proxy)==null,"ambiguous java agent excluded");
                }
                else Console.WriteLine("SKIP positive JDK identity case (JDK not installed in Program Files/Java)");
                string start=Path.Combine(proxy,"start.bat"); File.WriteAllText(start,"@echo off\r\nsetlocal\r\ncd /d \"%~dp0\"\r\njava -Xms256M -Xmx512M -jar \"%~dp0velocity.jar\"\r\n");
                Check(owner.Command("cmd.exe /c "+Q(start))==start && owner.Command("cmd.exe /c "+Q(start)+" & calc.exe")==null,"stock proxy launcher allowed, compound command refused");
                File.AppendAllText(start,"notepad.exe\r\n");
                Check(owner.Command("cmd.exe /c "+Q(start))==null,"modified mixed-purpose launcher refused despite approved directory");
                TestLegacyCopies(box);
                TestTaskMemory(adapters,host);
                TestDay10Tasks(box);
                Console.WriteLine("Total: "+checkedCases);
                return 0;
            }
            catch(Exception ex) { Console.Error.WriteLine(ex); return 1; }
            finally
            {
                Registry.CurrentUser.DeleteSubKeyTree(baseKey,false);
                // box is newly created under the supplied QA directory, never a live GMS root.
                Directory.Delete(box,true);
            }
        }
        static void TestApproval(string baseKey,string install,string startup,string common,string cmd,string link)
        {
            string qa=baseKey+@"\approval\";
            var a=new WindowsEntries(new[]{install},qa,startup,common);
            var entries=new List<Entry>();
            var notes=new List<string>();
            byte[] on=new byte[12]; on[0]=2;
            byte[] off=new byte[12]; off[0]=3; off[4]=17;
            string linkName=Path.GetFileName(link);
            using (var run=Registry.CurrentUser.CreateSubKey(qa+"Run"))
            using (var once=Registry.CurrentUser.CreateSubKey(qa+"RunOnce"))
            using (var approved=Registry.CurrentUser.CreateSubKey(qa+@"Explorer\StartupApproved\Run"))
            using (var folder=Registry.CurrentUser.CreateSubKey(qa+@"Explorer\StartupApproved\StartupFolder"))
            {
                foreach (string name in new[]{"active","disabled","bad-type","future"}) run.SetValue(name,cmd);
                once.SetValue("disabled",cmd);
                approved.SetValue("active",on); approved.SetValue("disabled",off);
                approved.SetValue("bad-type","uncertain"); approved.SetValue("future",new byte[12]);
                folder.SetValue(linkName,off);
                a.ScanRun(entries,notes); a.ScanStartup(entries,notes);
                Check(entries.Count==2 && entries.All(e=>e.Kind=="Run") && entries.Any(e=>e.Label.Contains("RunOnce")),
                    "disabled/unknown Run and startup-folder approval excluded, same-name RunOnce kept separate");
                Check(WindowsEntries.ApprovalGroup("HKLM","32","Run")=="Run32" &&
                    WindowsEntries.ApprovalGroup("HKLM","64","Run")=="Run" && WindowsEntries.ApprovalGroup("HKCU","32","Run")=="Run",
                    "machine WOW64 Run approval distinguished from native and shared user Run");
                var active=entries.Single(e=>e.Label.Contains("active"));
                approved.SetValue("active",off);
                Check(Refused(()=>a.Write(active,active.After)) && (string)run.GetValue("active")==cmd,
                    "approval disabled after preview blocks removal of the active Run value");
                approved.SetValue("active",on); a.Write(active,active.After);
                approved.SetValue("active",off); a.Write(active,active.Before);
                Check(((byte[])approved.GetValue("active")).SequenceEqual(off) && (string)run.GetValue("active")==cmd,
                    "restoring an owned Run registration retains the user's subsequent disabled approval bytes");
                folder.SetValue(linkName,on); entries.Clear(); a.ScanStartup(entries,notes);
                var eLink=entries.Single();
                folder.SetValue(linkName,new byte[]{2});
                Check(Refused(()=>a.Write(eLink,eLink.After)) && File.Exists(link),"unknown approval after preview keeps the startup shortcut in place");
                folder.SetValue(linkName,on); a.Write(eLink,eLink.After); a.Write(eLink,eLink.Before);
                Check(((byte[])folder.GetValue(linkName)).SequenceEqual(on) && ((byte[])approved.GetValue("disabled")).SequenceEqual(off) &&
                    (string)approved.GetValue("bad-type")=="uncertain","Run and StartupFolder approval data preserved byte-for-byte");
            }
        }
        // The synthetic PE carries the Oracle shim resource fields. A real junction
        // is created only inside the test directory. Neither Java nor a task is run.
        static void MakeShim(string target)
        {
            string outFile=Path.Combine(target,"shimconsole.exe");
            using (var compiler=new CSharpCodeProvider())
            {
                var options=new CompilerParameters(new[]{"System.dll"},outFile);
                options.GenerateExecutable=true;
                var compiled=compiler.CompileAssemblyFromSource(options,
                    "using System.Reflection; [assembly: AssemblyTitle(\"Java Platform SE binary\")] "+
                    "[assembly: AssemblyCompany(\"Oracle Corporation\")] class Stub { static void Main() {} }");
                if (compiled.Errors.HasErrors) throw new InvalidOperationException(compiled.Errors[0].ToString());
            }
            File.Move(outFile,Path.Combine(target,"java.exe"));
        }
        static void Junction(string alias,string target)
        {
            string command="New-Item -ItemType Junction -Path $env:GMS_QA_LINK -Target $env:GMS_QA_DEST -ErrorAction Stop | Out-Null";
            var start=new ProcessStartInfo(Path.Combine(Environment.SystemDirectory,@"WindowsPowerShell\v1.0\powershell.exe"),
                "-NoProfile -NonInteractive -EncodedCommand "+Convert.ToBase64String(System.Text.Encoding.Unicode.GetBytes(command)));
            start.CreateNoWindow=true; start.UseShellExecute=false;
            start.EnvironmentVariables["GMS_QA_LINK"]=alias;
            start.EnvironmentVariables["GMS_QA_DEST"]=target;
            using (var child=Process.Start(start)) { child.WaitForExit(); if (child.ExitCode!=0) throw new IOException("QA junction creation failed."); }
        }
        static void TestDay10Tasks(string box)
        {
            string pd=Path.Combine(box,"ProgramData"),common=Path.Combine(box,"Common Files");
            string vendor=Path.Combine(common,@"Oracle\Java");
            string target=Directory.CreateDirectory(Path.Combine(vendor,"javapath_target_607390")).FullName;
            string alias=Path.Combine(vendor,"javapath");
            string shim=Path.Combine(alias,"java.exe");
            MakeShim(target);
            Junction(alias,target);
            try
            {
                string root=Directory.CreateDirectory(Path.Combine(pd,"GeumyiServerCenter")).FullName;
                var owner=new WindowsOwnership(new[]{root},pd,new[]{common});
                var a=new WindowsEntries(new[]{root},"",box,box,owner);
                string reason;
                Check(JavaLauncher.Image(shim,new[]{common})==Path.Combine(target,"java.exe") &&
                    JavaLauncher.IsShim(Path.Combine(target,"java.exe"),new[]{common}),"Oracle alias and physical WMI shim identity resolve to the same local image");
                Check(JavaLauncher.Image(shim,new[]{box})==null,"identical Oracle path outside a trusted Common Files root refused");
                foreach (string id in new[]{"wild","playground","other"})
                {
                    string task=@"\Geumyi Day10 Velocity "+id;
                    string dir=Directory.CreateDirectory(owner.Day10Directory(id)).FullName;
                    string jar=Path.Combine(dir,"velocity.jar");
                    File.WriteAllText(jar,"inert"); File.WriteAllText(Path.Combine(dir,"velocity.toml"),"inert");
                    var doc=new XmlDocument();
                    doc.LoadXml("<Task xmlns='http://schemas.microsoft.com/windows/2004/02/mit/task'><Triggers><BootTrigger/></Triggers>"+
                        "<Actions><Exec><Command/><Arguments>-Xms256M -Xmx512M -jar velocity.jar</Arguments><WorkingDirectory/></Exec></Actions></Task>");
                    var action=doc.GetElementsByTagName("Exec")[0];
                    action["Command"].InnerText=shim; action["WorkingDirectory"].InnerText=dir;
                    Check(a.RegisteredTaskProof(task,doc,out reason)==jar,"stock Day10 boot task + junction + working directory + relative jar identified for "+id);
                    Check(a.RegisteredTaskProof(@"\Microsoft\Windows\AppxDeploymentClient\UCPD velocity",doc,out reason)==null &&
                        a.RegisteredTaskProof(@"\mICROSOFT\Windows\Diagnosis\RecommendedTroubleshootingScanner",doc,out reason)==null,
                        "Windows protected task paths excluded even with identical GMS actions for "+id);
                    Check(Refused(()=>a.Read(new Entry {Kind="Task",Id=@"\Microsoft\Windows\AppxDeploymentClient\UCPD velocity",Before=doc.OuterXml})),
                        "journal cannot access a Windows protected task");
                    string sibling=id=="wild"?"playground":"wild";
                    Check(a.RegisteredTaskProof(@"\Geumyi Day10 Velocity "+sibling,doc,out reason)==null,"Day10 task cannot claim sibling directory "+id);
                    action["WorkingDirectory"].InnerText="";
                    Check(a.RegisteredTaskProof(task,doc,out reason)==null,"relative jar without scheduler working directory rejected for "+id);
                    action["WorkingDirectory"].InnerText=dir;
                    action["Arguments"].InnerText="-javaagent:other -jar velocity.jar";
                    Check(a.RegisteredTaskProof(task,doc,out reason)==null,"ambiguous java arguments rejected for "+id);
                }
                var visibilityNotes=new List<string>();
                a.NoteMissingDay10(new HashSet<string>(StringComparer.OrdinalIgnoreCase){@"\Geumyi Day10 Velocity WILD"},visibilityNotes);
                Check(visibilityNotes.Count==2 && visibilityNotes.Any(n=>n.Contains("playground")) &&
                    visibilityNotes.Any(n=>n.Contains("other")),"invisible Day10 tasks with validated assets receive separate missing-or-inaccessible diagnostics");
            }
            finally { Directory.Delete(alias,false); }
            string outside=Directory.CreateDirectory(Path.Combine(box,"javapath_target_607390")).FullName;
            File.Copy(Path.Combine(target,"java.exe"),Path.Combine(outside,"java.exe"));
            Junction(alias,outside);
            try { Check(JavaLauncher.Image(shim,new[]{common})==null,"Oracle-named junction redirected outside the vendor directory rejected"); }
            finally { Directory.Delete(alias,false); }
        }
        static void TestLegacyCopies(string box)
        {
            string pd=Environment.GetFolderPath(Environment.SpecialFolder.CommonApplicationData);
            string copyRoot=Directory.CreateDirectory(Path.Combine(box,"pd")).FullName;
            string ps=Path.Combine(Environment.SystemDirectory,@"WindowsPowerShell\v1.0\powershell.exe");
            foreach (string name in new[]{"MinecraftServer","MinecraftPlaygroundServer"})
            {
                string src=Path.Combine(pd,name);
                if (!File.Exists(Path.Combine(src,"BootStart.ps1"))) { Console.WriteLine("SKIP legacy positive copy "+name+" (profile unavailable)"); continue; }
                string dest=Directory.CreateDirectory(Path.Combine(copyRoot,name)).FullName;
                Directory.CreateDirectory(Path.Combine(dest,"Manager"));
                File.WriteAllText(Path.Combine(dest,"server_path.txt"),"inert");
                var o=new WindowsOwnership(new[]{dest},copyRoot);
                foreach(string n in new[]{"BootStart.ps1","StartServer.ps1","launch_console.cmd","launch_server.cmd","launch_web.cmd"})
                {
                    string path=Path.Combine(dest,n);
                    if (!File.Exists(Path.Combine(src,n))) continue;
                    File.Copy(Path.Combine(src,n),path);
                    string raw=Path.GetExtension(n)==".ps1" ? Q(ps)+" -NoProfile -ExecutionPolicy Bypass -File "+Q(path) : "cmd.exe /d /c "+Q(path);
                    Check(o.Command(raw)==path,"legacy fingerprint and exact invocation "+name+"/"+n);
                    Check(o.Command(Q(ps)+" -Command "+Q(path))==null && o.Command(raw+" -extra")==null,"unexpected shell/args rejected "+name+"/"+n);
                    File.AppendAllText(path," ");
                    Check(o.Command(raw)==null,"edited legacy content rejected "+name+"/"+n);
                }
            }
        }
        static void TestTaskMemory(WindowsEntries a,string host)
        {
            dynamic svc=Activator.CreateInstance(Type.GetTypeFromProgID("Schedule.Service",true));
            svc.Connect();
            dynamic d=svc.NewTask(0);
            try
            {
                dynamic tr=d.Triggers.Create(8); dynamic off=d.Triggers.Create(9); off.Enabled=false;
                dynamic action=d.Actions.Create(0); action.Path=host;
                var doc=new XmlDocument(); doc.LoadXml((string)d.XmlText);
                Check(a.TaskProof(doc)==host,"detached Windows Task Scheduler definition matches Host action");
                string before=doc.OuterXml;
                string after=WindowsEntries.DisabledTriggers(before);
                dynamic afterDef=svc.NewTask(0); afterDef.XmlText=after;
                Check(after!=before && !(bool)afterDef.Triggers.Item(1).Enabled && !(bool)afterDef.Triggers.Item(2).Enabled && (bool)afterDef.Settings.Enabled,"disables active trigger, preserves disabled trigger and task-wide enabled state");
                var reread=new XmlDocument(); reread.LoadXml((string)afterDef.XmlText);
                Check(WindowsEntries.DisabledTriggers(after)==null,"already-disabled triggers need no registration");
                afterDef.XmlText=before;
                reread.LoadXml((string)afterDef.XmlText);
                Check(reread.OuterXml==before && (bool)afterDef.Triggers.Item(1).Enabled && !(bool)afterDef.Triggers.Item(2).Enabled,"restore COM XML matches exact original definition and mixed trigger states");
                // A registered definition can omit defaults that detached COM writes back.
                // Exercise the case using only in-memory definitions, without registering a task.
                var compact=new XmlDocument(); compact.LoadXml(before);
                var settings=compact.GetElementsByTagName("Settings")[0];
                settings.RemoveChild(compact.GetElementsByTagName("Priority")[0]);
                var boot=compact.GetElementsByTagName("BootTrigger")[0];
                boot.RemoveChild(boot["Enabled"]);
                var original=compact.OuterXml;
                afterDef.XmlText=original;
                reread.LoadXml((string)afterDef.XmlText);
                Check(reread.OuterXml!=original,"detached COM expands defaults from a compact registered XML fixture");
                var updated=new XmlDocument(); updated.LoadXml(WindowsEntries.DisabledTriggers(original));
                var newBoot=updated.GetElementsByTagName("BootTrigger")[0];
                afterDef.XmlText=updated.OuterXml;
                Check(!(bool)afterDef.Triggers.Item(1).Enabled && (bool)afterDef.Settings.AllowDemandStart,"compact timing definition permits demand start after disabling triggers");
                newBoot.RemoveChild(newBoot["Enabled"]);
                Check(updated.OuterXml==original,"only the previously omitted Enabled element changed in compact XML");
                var triggerParent=boot.ParentNode;
                var timed=compact.CreateElement("TimeTrigger",boot.NamespaceURI);
                var boundary=compact.CreateElement("StartBoundary",boot.NamespaceURI);
                boundary.InnerText="2036-11-25T12:30:00+00:00"; timed.AppendChild(boundary);
                triggerParent.ReplaceChild(timed,boot);
                original=compact.OuterXml;
                string precise=WindowsEntries.DisabledTriggers(original);
                var legacy=typeof(WindowsEntries).GetMethod("LegacyDisabledTriggers",System.Reflection.BindingFlags.Static|System.Reflection.BindingFlags.NonPublic);
                string expanded=(string)legacy.Invoke(null,new object[]{svc,original});
                updated.LoadXml(precise);
                var live=updated.GetElementsByTagName("TimeTrigger")[0];
                live.AppendChild(live.RemoveChild(live["Enabled"]));
                Check(updated.OuterXml!=precise && WindowsEntries.RecognizedTaskState(updated.OuterXml,original,precise,precise)==precise,"registered trigger order maps to the precise 3.0.1 journal state");
                Check(expanded!=precise && WindowsEntries.RecognizedTaskState(updated.OuterXml,original,expanded,precise)==expanded,"3.0.0 expanded journal still recognizes Windows registered compact state");
                live["StartBoundary"].InnerText="2036-11-26T12:30:00+00:00";
                bool rejected=false;
                try { WindowsEntries.RecognizedTaskState(updated.OuterXml,original,expanded,precise); }
                catch (InvalidDataException) { rejected=true; }
                Check(rejected,"a changed task schedule is rejected for legacy recovery");
                dynamic extra=d.Actions.Create(0); extra.Path="notepad.exe"; doc.LoadXml((string)d.XmlText);
                Check(a.TaskProof(doc)==null,"mixed task with unrelated second action excluded");
                Marshal.ReleaseComObject(extra); Marshal.ReleaseComObject(afterDef);
                Marshal.ReleaseComObject(off); Marshal.ReleaseComObject(tr); Marshal.ReleaseComObject(action);
            }
            finally { Marshal.ReleaseComObject(d); Marshal.ReleaseComObject(svc); }
        }
    }
}
